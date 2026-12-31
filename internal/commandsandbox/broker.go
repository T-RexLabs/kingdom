// Package commandsandbox manages the outbound HTTPS broker for a shell command.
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
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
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
	AllowedHosts []string
	DeniedCIDRs  []netip.Prefix
	// SocketDir enables a Unix socket for a trusted namespace relay.
	SocketDir string

	lookup         func(context.Context, string) ([]netip.Addr, error)
	interfaceAddrs func() ([]net.Addr, error)
	dial           func(context.Context, string, string) (net.Conn, error)
}

// Broker owns one isolated HTTPS proxy and all its tunnels for a command.
// ProxyURL contains a credential and only belongs in the shell's environment.
type Broker struct {
	ProxyURL   string
	SocketPath string

	ctx            context.Context
	cancel         context.CancelFunc
	server         *http.Server
	listener       net.Listener
	portHold       *os.File
	socketDir      string
	hosts          map[string]struct{}
	denied         []netip.Prefix
	credential     []byte
	lookup         func(context.Context, string) ([]netip.Addr, error)
	interfaceAddrs func() ([]net.Addr, error)
	dial           func(context.Context, string, string) (net.Conn, error)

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
	hosts := make(map[string]struct{}, len(opts.AllowedHosts))
	for _, host := range opts.AllowedHosts {
		canonical, ok := canonicalHostname(host)
		if !ok {
			return nil, fmt.Errorf("invalid approved HTTPS hostname %q", host)
		}
		hosts[canonical] = struct{}{}
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("HTTPS broker requires at least one approved hostname")
	}
	for _, prefix := range opts.DeniedCIDRs {
		if !prefix.IsValid() {
			return nil, fmt.Errorf("invalid denied HTTPS network prefix")
		}
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate HTTPS proxy credential: %w", err)
	}
	password := hex.EncodeToString(secret)

	var socketDir, socketPath string
	var listener net.Listener
	var portHold *os.File
	var err error
	if opts.SocketDir != "" {
		socketDir, err = os.MkdirTemp(opts.SocketDir, "sp-")
		if err != nil {
			return nil, fmt.Errorf("create HTTPS proxy socket directory: %w", err)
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
		return nil, fmt.Errorf("listen for sandbox HTTPS proxy: %w", err)
	}
	proxyAddress := listener.Addr().String()
	if socketPath != "" {
		proxyAddress = RelayAddress
	}
	if opts.lookup == nil {
		opts.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			// An absolute name keeps the system resolver's search list out of policy.
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
		}
	}
	if opts.interfaceAddrs == nil {
		opts.interfaceAddrs = net.InterfaceAddrs
	}
	if opts.dial == nil {
		dialer := &net.Dialer{Timeout: 4 * time.Second}
		opts.dial = dialer.DialContext
	}
	ctx, cancel := context.WithCancel(parent)
	proxy := url.URL{Scheme: "http", Host: proxyAddress, User: url.UserPassword(proxyUser, password)}
	b := &Broker{
		ProxyURL: proxy.String(), SocketPath: socketPath,
		ctx: ctx, cancel: cancel, listener: listener, portHold: portHold, socketDir: socketDir,
		hosts: hosts, denied: slices.Clone(opts.DeniedCIDRs), credential: []byte(proxyUser + ":" + password),
		lookup: opts.lookup, interfaceAddrs: opts.interfaceAddrs, dial: opts.dial,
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

// DuplicateReservation gives the guardian caller-owned descriptors that keep
// this broker's port reserved even after the broker stops accepting requests:
// the listener, and on macOS the port hold on every other local address.
func (b *Broker) DuplicateReservation() (listener, portHold *os.File, err error) {
	tcp, ok := b.listener.(*net.TCPListener)
	if !ok {
		return nil, nil, fmt.Errorf("sandbox HTTPS proxy does not listen on TCP")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.ctx.Err() != nil {
		return nil, nil, net.ErrClosed
	}
	listener, err = duplicateTCPListener(tcp)
	if err != nil {
		return nil, nil, fmt.Errorf("reserve sandbox HTTPS proxy address: %w", err)
	}
	if b.portHold != nil {
		portHold, err = duplicatePortHold(b.portHold)
		if err != nil {
			_ = listener.Close()
			return nil, nil, fmt.Errorf("reserve sandbox HTTPS proxy port: %w", err)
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
		b.closeErr = b.server.Close()
		// Server.Close cannot close a listener that Serve has yet to register.
		if err := b.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			b.closeErr = errors.Join(b.closeErr, err)
		}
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
	if request.Method != http.MethodConnect || request.ContentLength != 0 || len(request.TransferEncoding) != 0 {
		http.Error(w, "only HTTPS CONNECT is supported", http.StatusMethodNotAllowed)
		return
	}
	hostname, port, err := net.SplitHostPort(request.RequestURI)
	hostname, validHostname := canonicalHostname(hostname)
	if _, approved := b.hosts[hostname]; err != nil || !validHostname || !approved || port != "443" {
		http.Error(w, "HTTPS destination is not approved", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), setupTimeout)
	defer cancel()
	addresses, err := b.resolve(ctx, hostname)
	if err != nil {
		http.Error(w, "HTTPS destination could not be reached under policy", http.StatusBadGateway)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "HTTPS tunnel is unavailable", http.StatusInternalServerError)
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
	hello, err := readApprovedClientHello(buffered.Reader, hostname)
	if err != nil {
		return
	}
	upstream, err := b.connect(ctx, addresses)
	if err != nil || !b.track(upstream) {
		return
	}
	defer b.untrack(upstream)
	if err := upstream.SetWriteDeadline(deadline); err != nil {
		return
	}
	if _, err := upstream.Write(hello); err != nil {
		return
	}
	if client.SetDeadline(time.Time{}) != nil || upstream.SetWriteDeadline(time.Time{}) != nil {
		return
	}
	tunnel(client, buffered.Reader, upstream)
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

func (b *Broker) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	addresses, err := b.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("no address for approved HTTPS destination")
	}
	for _, address := range addresses {
		if !publicAddress(address) {
			return nil, fmt.Errorf("nonpublic address for approved HTTPS destination")
		}
		for _, prefix := range b.denied {
			if prefix.Contains(address) || prefix.Contains(address.Unmap()) {
				return nil, fmt.Errorf("denied address for approved HTTPS destination")
			}
		}
	}
	if err := b.rejectLocalAddresses(addresses); err != nil {
		return nil, err
	}
	return addresses, nil
}

func (b *Broker) connect(ctx context.Context, addresses []netip.Addr) (net.Conn, error) {
	for _, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A host address can change while the broker waits for ClientHello or
		// tries another DNS answer. Check the selected address at dial time too.
		if err := b.rejectLocalAddresses([]netip.Addr{address}); err != nil {
			return nil, err
		}
		connection, err := b.dial(ctx, "tcp", net.JoinHostPort(address.Unmap().String(), "443"))
		if err == nil {
			return connection, nil
		}
	}
	return nil, fmt.Errorf("dial approved HTTPS destination")
}

func (b *Broker) rejectLocalAddresses(addresses []netip.Addr) error {
	interfaces, err := b.interfaceAddrs()
	if err != nil {
		return fmt.Errorf("enumerate host interface addresses: %w", err)
	}
	for _, interfaceAddress := range interfaces {
		var ip net.IP
		switch address := interfaceAddress.(type) {
		case *net.IPNet:
			ip = address.IP
		case *net.IPAddr:
			ip = address.IP
		default:
			return fmt.Errorf("unsupported host interface address type %T", address)
		}
		local, ok := netip.AddrFromSlice(ip)
		if !ok {
			return fmt.Errorf("invalid host interface address")
		}
		for _, address := range addresses {
			if local.Unmap() == address.Unmap() {
				return fmt.Errorf("host interface address for approved HTTPS destination")
			}
		}
	}
	return nil
}

func canonicalHostname(host string) (string, bool) {
	host = strings.TrimSuffix(host, ".")
	lastDot := strings.LastIndexByte(host, '.')
	if len(host) > 253 || lastDot < 0 || strings.Trim(host[lastDot+1:], "0123456789") == "" {
		return "", false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for i := range len(label) {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return "", false
			}
		}
	}
	return strings.ToLower(host), true
}

// Special-purpose addresses with global-unicast syntax are still outside the
// public destination boundary. IPv6 is limited to the public allocation.
var reservedAddresses = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicIPv6 = netip.MustParsePrefix("2000::/3")

func publicAddress(address netip.Addr) bool {
	if address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() || (address.Is6() && !publicIPv6.Contains(address)) {
		return false
	}
	for _, prefix := range reservedAddresses {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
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
	return canonicalHostname(string(name))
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
