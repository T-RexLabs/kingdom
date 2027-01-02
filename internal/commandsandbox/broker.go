// Package commandsandbox manages the outbound proxy for a shell command.
package commandsandbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
	policy     netaccess.Policy
	dialer     netaccess.Dialer
	visits     netaccess.Recorder
	credential []byte

	mu          sync.Mutex
	connections map[net.Conn]struct{}
	closed      bool
	closeOnce   sync.Once
	closeErr    error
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
		policy: opts.Policy, dialer: opts.dialer, credential: []byte(proxyUser + ":" + password),
		connections: map[net.Conn]struct{}{},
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
func (b *Broker) Visits() []netaccess.Visit { return b.visits.Visits() }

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
		for connection := range b.connections {
			_ = connection.Close()
		}
		b.mu.Unlock()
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
	if request.Method == http.MethodConnect {
		b.tunnelRequest(w, request)
		return
	}
	b.forward(w, request)
}

// tunnelRequest opens a CONNECT tunnel to any port of an allowed host.
func (b *Broker) tunnelRequest(w http.ResponseWriter, request *http.Request) {
	if request.ContentLength != 0 || len(request.TransferEncoding) != 0 {
		http.Error(w, "a CONNECT request has no body", http.StatusBadRequest)
		return
	}
	host, port, err := splitHostPort(request.RequestURI, 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), setupTimeout)
	defer cancel()
	decision, addresses, err := b.dialer.Resolve(ctx, b.policy, host, port)
	if err != nil {
		b.visits.Record(host, port, err)
		refuse(w, host, port, err)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "tunnel is unavailable", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	if !b.track(client) {
		return
	}
	defer b.untrack(client)
	deadline, _ := ctx.Deadline()
	if err := client.SetDeadline(deadline); err != nil {
		return
	}
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buffered.Flush() != nil {
		return
	}
	// Under Limited, a host that isn't listed, such as a registry, is reached
	// only by TLS that names it: a plain request through its shared front end
	// could name any site that front end serves. A listed host, and every host
	// under Full, tunnels at once, so a server that speaks first works.
	var first []byte
	if b.policy.Level == netaccess.Limited && !decision.Listed {
		if first, err = readApprovedClientHello(buffered.Reader, strings.TrimSuffix(strings.ToLower(host), ".")); err != nil {
			b.visits.Record(host, port, &netaccess.Refusal{Host: host, Port: port, Reason: "under Limited, a package registry is reached only over TLS that names it"})
			return
		}
	}
	upstream, err := b.dialer.Connect(ctx, b.policy, decision, host, addresses, port)
	b.visits.Record(host, port, err)
	if err != nil || !b.track(upstream) {
		return
	}
	defer b.untrack(upstream)
	if err := upstream.SetWriteDeadline(deadline); err != nil {
		return
	}
	if len(first) > 0 {
		if _, err := upstream.Write(first); err != nil {
			return
		}
	}
	if client.SetDeadline(time.Time{}) != nil || upstream.SetWriteDeadline(time.Time{}) != nil {
		return
	}
	tunnel(client, buffered.Reader, upstream)
}

// forward sends a plain http:// request to an allowed host. A redirect comes
// back to the command, whose next request is checked again.
func (b *Broker) forward(w http.ResponseWriter, request *http.Request) {
	if !request.URL.IsAbs() || request.URL.Scheme != "http" {
		http.Error(w, "the proxy forwards http:// addresses; https goes through CONNECT", http.StatusBadRequest)
		return
	}
	host, port, err := splitHostPort(request.URL.Host, 80)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), setupTimeout)
	decision, addresses, err := b.dialer.Resolve(ctx, b.policy, host, port)
	cancel()
	if err != nil {
		b.visits.Record(host, port, err)
		refuse(w, host, port, err)
		return
	}
	// A download can outlast the setup deadlines the server applies.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Time{})
	_ = controller.SetWriteDeadline(time.Time{})
	proxy := &httputil.ReverseProxy{
		// The outgoing request keeps its absolute URL and Host; the proxy
		// drops hop-by-hop headers, the proxy credential among them.
		Rewrite: func(*httputil.ProxyRequest) {},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				connection, err := b.dialer.Connect(ctx, b.policy, decision, host, addresses, port)
				b.visits.Record(host, port, err)
				return connection, err
			},
			DisableKeepAlives: true,
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) { refuse(w, host, port, err) },
	}
	proxy.ServeHTTP(w, request)
}

// refuse answers a refused or unreachable destination with Kingdom's reason.
func refuse(w http.ResponseWriter, host string, port int, err error) {
	var refusal *netaccess.Refusal
	if errors.As(err, &refusal) {
		http.Error(w, refusal.Error(), http.StatusForbidden)
		return
	}
	http.Error(w, fmt.Sprintf("Kingdom couldn't reach %s: %s", net.JoinHostPort(host, strconv.Itoa(port)), err), http.StatusBadGateway)
}

func splitHostPort(value string, defaultPort int) (string, int, error) {
	host, rawPort, err := net.SplitHostPort(value)
	if err != nil {
		if defaultPort == 0 {
			return "", 0, fmt.Errorf("%q names no port", value)
		}
		host, rawPort = strings.Trim(value, "[]"), strconv.Itoa(defaultPort)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 || host == "" {
		return "", 0, fmt.Errorf("%q is not a host and port", value)
	}
	return host, port, nil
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

func (b *Broker) track(connection net.Conn) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.ctx.Err() != nil {
		_ = connection.Close()
		return false
	}
	b.connections[connection] = struct{}{}
	return true
}

func (b *Broker) untrack(connection net.Conn) {
	_ = connection.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.connections, connection)
}

// readApprovedClientHello validates the first TLS handshake before forwarding
// anything to the approved peer. It preserves the exact TLS records for replay.
func readApprovedClientHello(reader *bufio.Reader, hostname string) ([]byte, error) {
	const (
		maxTLSRecord   = 1 << 14
		maxClientHello = 64 << 10
		maxRecords     = 32
	)
	var records bytes.Buffer
	var handshake []byte
	for range maxRecords {
		var header [5]byte
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			return nil, err
		}
		length := int(binary.BigEndian.Uint16(header[3:]))
		if header[0] != 22 || header[1] != 3 || header[2] < 1 || header[2] > 3 || length == 0 || length > maxTLSRecord {
			return nil, fmt.Errorf("invalid TLS handshake record")
		}
		start := len(handshake)
		handshake = append(handshake, make([]byte, length)...)
		if _, err := io.ReadFull(reader, handshake[start:]); err != nil {
			return nil, err
		}
		records.Write(header[:])
		records.Write(handshake[start:])
		if len(handshake) < 4 {
			continue
		}
		helloLength := int(handshake[1])<<16 | int(handshake[2])<<8 | int(handshake[3])
		if handshake[0] != 1 || helloLength > maxClientHello {
			return nil, fmt.Errorf("invalid TLS ClientHello")
		}
		if len(handshake) < 4+helloLength {
			continue
		}
		if !approvedClientHello(handshake[4:4+helloLength], hostname) {
			return nil, fmt.Errorf("TLS ClientHello does not identify the approved destination")
		}
		return records.Bytes(), nil
	}
	return nil, fmt.Errorf("TLS ClientHello uses too many records")
}

func approvedClientHello(hello []byte, hostname string) bool {
	const versionAndRandomSize = 2 + 32
	if len(hello) < versionAndRandomSize || hello[0] != 3 || hello[1] < 1 || hello[1] > 3 {
		return false
	}
	rest := hello[versionAndRandomSize:]
	sessionID, ok := readVector(&rest, 1)
	if !ok || len(sessionID) > 32 {
		return false
	}
	ciphers, ok := readVector(&rest, 2)
	if !ok || len(ciphers) == 0 || len(ciphers)%2 != 0 {
		return false
	}
	compression, ok := readVector(&rest, 1)
	if !ok || len(compression) == 0 {
		return false
	}
	extensions, ok := readVector(&rest, 2)
	if !ok || len(rest) != 0 {
		return false
	}
	var serverName string
	seen := make(map[uint16]struct{})
	for len(extensions) != 0 {
		if len(extensions) < 4 {
			return false
		}
		kind := binary.BigEndian.Uint16(extensions)
		extensions = extensions[2:]
		value, ok := readVector(&extensions, 2)
		_, duplicate := seen[kind]
		if !ok || duplicate || kind == 0xfe0d { // encrypted_client_hello
			return false
		}
		seen[kind] = struct{}{}
		if kind == 0 { // server_name
			serverName, ok = clientServerName(value)
			if !ok {
				return false
			}
		}
	}
	return serverName == hostname
}

func clientServerName(extension []byte) (string, bool) {
	names, ok := readVector(&extension, 2)
	if !ok || len(extension) != 0 || len(names) == 0 || names[0] != 0 {
		return "", false
	}
	names = names[1:]
	name, ok := readVector(&names, 2)
	if !ok || len(names) != 0 {
		return "", false
	}
	return strings.TrimSuffix(strings.ToLower(string(name)), "."), true
}

func readVector(data *[]byte, width int) ([]byte, bool) {
	input := *data
	if len(input) < width {
		return nil, false
	}
	length := int(input[0])
	if width == 2 {
		length = int(binary.BigEndian.Uint16(input))
	}
	if len(input)-width < length {
		return nil, false
	}
	*data = input[width+length:]
	return input[width : width+length], true
}

func tunnel(client net.Conn, clientInput io.Reader, upstream net.Conn) {
	var streams sync.WaitGroup
	streams.Go(func() { copyTunnel(upstream, clientInput, client) })
	streams.Go(func() { copyTunnel(client, upstream, upstream) })
	streams.Wait()
}

func copyTunnel(destination net.Conn, source io.Reader, sourceConnection net.Conn) {
	if _, err := io.Copy(destination, source); err != nil {
		_ = destination.Close()
		_ = sourceConnection.Close()
		return
	}
	if half, ok := destination.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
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
