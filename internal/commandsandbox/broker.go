// Package commandsandbox manages the outbound proxy for a shell command.
package commandsandbox

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kingdom/internal/loopback"
	"kingdom/internal/netaccess"
)

const (
	// RelayAddress is the loopback address advertised inside Linux namespaces.
	RelayAddress = "127.0.0.1:18443"
	proxyUser    = "kingdom"
	setupTimeout = 10 * time.Second
	maxClients   = 64
)

// Options describes the immutable egress rules and listener for a command.
type Options struct {
	Policy netaccess.Policy
	// SocketDir enables a Unix socket for a trusted namespace relay.
	SocketDir string

	dialer netaccess.Dialer
}

// Broker owns one isolated proxy and all its tunnels for a command: HTTPS
// and other protocols through CONNECT to any port, plain HTTP forwarded.
// ProxyURL contains a credential and only belongs in the shell's environment.
type Broker struct {
	ProxyURL   string
	SocketPath string

	ctx        context.Context
	cancel     context.CancelFunc
	server     *http.Server
	listener   net.Listener
	portHold   *os.File
	socketDir  string
	proxy      *netaccess.Proxy
	credential []byte

	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

// NewBroker starts a proxy reachable through either IPv4 loopback or a private
// Unix socket. The platform sandbox must independently deny direct egress.
func NewBroker(parent context.Context, opts Options) (*Broker, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if opts.Policy.Level == netaccess.Off {
		return nil, fmt.Errorf("a command whose Internet Access is Off gets no proxy")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate proxy credential: %w", err)
	}
	password := hex.EncodeToString(secret)

	var socketDir, socketPath string
	var listener net.Listener
	var portHold *os.File
	var err error
	if opts.SocketDir != "" {
		socketDir, err = os.MkdirTemp(opts.SocketDir, "sp-")
		if err != nil {
			return nil, fmt.Errorf("create proxy socket directory: %w", err)
		}
		socketPath = filepath.Join(socketDir, "proxy.sock")
		listener, err = net.Listen("unix", socketPath)
	} else {
		listener, portHold, err = ReserveLoopbackPort(parent)
	}
	if err != nil {
		if socketDir != "" {
			_ = os.RemoveAll(socketDir)
		}
		return nil, fmt.Errorf("listen for sandbox proxy: %w", err)
	}
	proxyAddress := listener.Addr().String()
	if socketPath != "" {
		proxyAddress = RelayAddress
	}
	ctx, cancel := context.WithCancel(parent)
	proxy := url.URL{Scheme: "http", Host: proxyAddress, User: url.UserPassword(proxyUser, password)}
	b := &Broker{
		ProxyURL: proxy.String(), SocketPath: socketPath,
		ctx: ctx, cancel: cancel, listener: listener, portHold: portHold, socketDir: socketDir,
		proxy:      &netaccess.Proxy{Policy: func() (netaccess.Policy, error) { return opts.Policy, nil }, Dialer: opts.dialer},
		credential: []byte(proxyUser + ":" + password),
	}
	b.server = &http.Server{
		Handler: b, ReadHeaderTimeout: setupTimeout, WriteTimeout: setupTimeout, MaxHeaderBytes: 8 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	b.server.SetKeepAlivesEnabled(false)
	context.AfterFunc(ctx, func() { _ = b.Close() })
	go func() {
		_ = b.server.Serve(&boundedListener{Listener: listener, ctx: ctx, clients: make(chan struct{}, maxClients)})
		_ = b.Close()
	}()
	return b, nil
}

// Visits are the hosts the command asked for and what became of each.
func (b *Broker) Visits() []netaccess.Visit { return b.proxy.Visits.Visits() }

// DuplicateReservation gives the guardian caller-owned descriptors that keep
// this broker's port reserved even after the broker stops accepting requests:
// the listener, and on macOS the port hold on every other local address.
func (b *Broker) DuplicateReservation() (listener, portHold *os.File, err error) {
	tcp, ok := b.listener.(*net.TCPListener)
	if !ok {
		return nil, nil, fmt.Errorf("sandbox proxy does not listen on TCP")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.ctx.Err() != nil {
		return nil, nil, net.ErrClosed
	}
	listener, err = duplicateTCPListener(tcp)
	if err != nil {
		return nil, nil, fmt.Errorf("reserve sandbox proxy address: %w", err)
	}
	if b.portHold != nil {
		portHold, err = duplicatePortHold(b.portHold)
		if err != nil {
			_ = listener.Close()
			return nil, nil, fmt.Errorf("reserve sandbox proxy port: %w", err)
		}
	}
	return listener, portHold, nil
}

// Close revokes access and terminates both ends of all active tunnels.
func (b *Broker) Close() error {
	b.closeOnce.Do(func() {
		b.cancel()
		b.mu.Lock()
		b.closed = true
		b.mu.Unlock()
		b.proxy.Close()
		b.closeErr = errors.Join(b.server.Close(), loopback.Close(b.listener))
		if b.portHold != nil {
			b.closeErr = errors.Join(b.closeErr, b.portHold.Close())
		}
		if b.socketDir != "" {
			b.closeErr = errors.Join(b.closeErr, os.RemoveAll(b.socketDir))
		}
	})
	return b.closeErr
}

func (b *Broker) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if !b.authorized(request.Header.Values("Proxy-Authorization")) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="Kingdom shell"`)
		http.Error(w, "proxy authorization required", http.StatusProxyAuthRequired)
		return
	}
	b.proxy.ServeHTTP(w, request)
}

func (b *Broker) authorized(values []string) bool {
	if len(values) != 1 {
		return false
	}
	scheme, value, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	presented, err := base64.StdEncoding.DecodeString(value)
	return err == nil && subtle.ConstantTimeCompare(presented, b.credential) == 1
}

type boundedListener struct {
	net.Listener
	ctx     context.Context
	clients chan struct{}
}

func (l *boundedListener) Accept() (net.Conn, error) {
	select {
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	case l.clients <- struct{}{}:
	}
	connection, err := l.Listener.Accept()
	if err != nil {
		<-l.clients
		return nil, err
	}
	return &boundedConn{Conn: connection, clients: l.clients}, nil
}

type boundedConn struct {
	net.Conn
	clients chan struct{}
	once    sync.Once
}

func (c *boundedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { <-c.clients })
	return err
}

func (c *boundedConn) CloseWrite() error {
	return c.Conn.(interface{ CloseWrite() error }).CloseWrite()
}
