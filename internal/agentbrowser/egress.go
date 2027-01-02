package agentbrowser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/loopback"
	"kingdom/internal/netaccess"
	"kingdom/internal/processguardian"
)

// egress is a browser's forward proxy, its only way out: the sandbox lets
// the browser reach this one port, and the browser sends every request
// here. Kingdom's own destinations, the run's preview and the showcases, are
// looked up as each request comes, so a preview that starts after the
// browser is reachable at once. Every other host goes through netaccess under
// the run's Internet Access, as its commands' traffic does.
type egress struct {
	listener net.Listener
	// hold keeps the port on every other address of a Mac while the browser
	// may use it; nil elsewhere.
	hold   *os.File
	port   int
	server *http.Server
	// kingdom are Kingdom's own destinations, reached directly.
	kingdom destinations
	web     *netaccess.Proxy

	mu      sync.Mutex
	tunnels map[net.Conn]struct{}
}

// destinations returns the hosts, as "localhost:port", that the run's pages
// may reach now.
type destinations func() map[string]bool

func openEgress(ctx context.Context, allowed destinations, network func() (netaccess.Policy, error)) (*egress, error) {
	listener, hold, err := commandsandbox.ReserveLoopbackPort(ctx)
	if err != nil {
		return nil, fmt.Errorf("reserve the browser's proxy port: %w", err)
	}
	e := &egress{listener: listener, hold: hold, port: listener.Addr().(*net.TCPAddr).Port, tunnels: map[net.Conn]struct{}{}, kingdom: allowed, web: &netaccess.Proxy{Policy: network}}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		// Kingdom's listeners hold both loopback addresses; the IPv4 one is
		// always there.
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, loopbackAddress(address))
		},
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
	forward := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", r.In.URL.Host
			r.Out.Host = r.In.URL.Host
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
	e.server = &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := strings.ToLower(r.Host)
			if r.Method != http.MethodConnect {
				host = strings.ToLower(r.URL.Host)
			}
			if !allowed()[host] {
				e.web.ServeHTTP(w, r)
				return
			}
			if r.Method == http.MethodConnect {
				e.tunnel(w, r, dialer, host)
				return
			}
			forward.ServeHTTP(w, r)
		}),
	}
	e.server.RegisterOnShutdown(transport.CloseIdleConnections)
	go func() {
		if err := e.server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("browser proxy stopped", "error", err)
		}
	}()
	return e, nil
}

// visits are what became of the hosts outside Kingdom that a page asked
// for, as host:port: refused, unreachable or reached. A host that never
// reached the proxy, such as one served from the browser's cache, has none.
func (e *egress) visits(hosts []string) []netaccess.Visit {
	kingdom := e.kingdom()
	var visits []netaccess.Visit
	for _, address := range hosts {
		host, rawPort, err := net.SplitHostPort(address)
		port, portErr := strconv.Atoi(rawPort)
		if err != nil || portErr != nil || kingdom[strings.ToLower(address)] {
			continue
		}
		if visit, ok := e.web.Visits.Find(host, port); ok {
			visits = append(visits, visit)
		}
	}
	return visits
}

// grant is the port the guardian lets the browser reach, with its hold.
func (e *egress) grant() *processguardian.LoopbackPort {
	return &processguardian.LoopbackPort{Port: e.port, Hold: e.hold}
}

// tunnel carries a CONNECT through to the host, as a browser sends a
// WebSocket, such as a dev server's hot reload, through its proxy.
func (e *egress) tunnel(w http.ResponseWriter, r *http.Request, dialer *net.Dialer, host string) {
	upstream, err := dialer.DialContext(r.Context(), "tcp", loopbackAddress(host))
	if err != nil {
		http.Error(w, "The address does not answer.", http.StatusBadGateway)
		return
	}
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if !e.track(conn, upstream) {
		_ = conn.Close()
		_ = upstream.Close()
		return
	}
	defer e.untrack(conn, upstream)
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(upstream, buffered)
		_ = upstream.Close()
		close(done)
	}()
	_, _ = io.Copy(conn, upstream)
	_ = conn.Close()
	<-done
}

// track keeps a tunnel's connections so close can end them; a closed egress
// takes none.
func (e *egress) track(conns ...net.Conn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tunnels == nil {
		return false
	}
	for _, conn := range conns {
		e.tunnels[conn] = struct{}{}
	}
	return true
}

func (e *egress) untrack(conns ...net.Conn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
		delete(e.tunnels, conn)
	}
}

// close stops the proxy and its tunnels, and lets go of the port. The
// browser behind it is already stopped.
func (e *egress) close() {
	_ = e.server.Close()
	e.web.Close()
	_ = loopback.Close(e.listener)
	e.mu.Lock()
	for conn := range e.tunnels {
		_ = conn.Close()
	}
	e.tunnels = nil
	e.mu.Unlock()
	if e.hold != nil {
		_ = e.hold.Close()
	}
}

// loopbackAddress is where a "localhost:port" host listens on IPv4.
func loopbackAddress(host string) string {
	_, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	return net.JoinHostPort("127.0.0.1", port)
}
