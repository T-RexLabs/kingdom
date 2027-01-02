package netaccess

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"
)

// setupTimeout bounds resolving a host, connecting to it and reading a
// tunnel's TLS handshake.
const setupTimeout = 10 * time.Second

// Proxy serves an HTTP proxy's requests under a Policy, the one enforcement
// point for commands and the browser: CONNECT tunnels to any port of an
// allowed host, and plain http:// requests are forwarded. It records what
// became of every host in Visits. Callers authenticate requests first.
type Proxy struct {
	// Policy is read for every request, so a change to the Allowed Hosts
	// applies at once.
	Policy func() (Policy, error)
	Dialer Dialer
	Visits Recorder

	mu          sync.Mutex
	connections map[net.Conn]struct{}
	closed      bool
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodConnect {
		p.tunnelRequest(w, request)
		return
	}
	p.forward(w, request)
}

// Close ends every tunnel and refuses new ones.
func (p *Proxy) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for connection := range p.connections {
		_ = connection.Close()
	}
	p.connections = nil
}

// tunnelRequest opens a CONNECT tunnel to any port of an allowed host.
func (p *Proxy) tunnelRequest(w http.ResponseWriter, request *http.Request) {
	if request.ContentLength != 0 || len(request.TransferEncoding) != 0 {
		http.Error(w, "a CONNECT request has no body", http.StatusBadRequest)
		return
	}
	host, port, err := splitHostPort(request.RequestURI, 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	policy, err := p.Policy()
	if err != nil {
		http.Error(w, "Kingdom couldn't read what this run may reach: "+err.Error(), http.StatusBadGateway)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), setupTimeout)
	defer cancel()
	decision, addresses, err := p.Dialer.Resolve(ctx, policy, host, port)
	if err != nil {
		p.Visits.Record(host, port, err)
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
	if !p.track(client) {
		return
	}
	defer p.untrack(client)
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
	if policy.Level == Limited && !decision.Listed {
		if first, err = readApprovedClientHello(buffered.Reader, strings.TrimSuffix(strings.ToLower(host), ".")); err != nil {
			p.Visits.Record(host, port, &Refusal{Host: host, Port: port, Reason: "under Limited, a package registry is reached only over TLS that names it"})
			return
		}
	}
	upstream, err := p.Dialer.Connect(ctx, policy, decision, host, addresses, port)
	p.Visits.Record(host, port, err)
	if err != nil || !p.track(upstream) {
		return
	}
	defer p.untrack(upstream)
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
// back to the client, whose next request is checked again.
func (p *Proxy) forward(w http.ResponseWriter, request *http.Request) {
	if !request.URL.IsAbs() || request.URL.Scheme != "http" {
		http.Error(w, "the proxy forwards http:// addresses; https goes through CONNECT", http.StatusBadRequest)
		return
	}
	host, port, err := splitHostPort(request.URL.Host, 80)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	policy, err := p.Policy()
	if err != nil {
		http.Error(w, "Kingdom couldn't read what this run may reach: "+err.Error(), http.StatusBadGateway)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), setupTimeout)
	decision, addresses, err := p.Dialer.Resolve(ctx, policy, host, port)
	cancel()
	if err != nil {
		p.Visits.Record(host, port, err)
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
				connection, err := p.Dialer.Connect(ctx, policy, decision, host, addresses, port)
				p.Visits.Record(host, port, err)
				return connection, err
			},
			DisableKeepAlives: true,
		},
		FlushInterval: -1,
		ErrorHandler:  func(w http.ResponseWriter, _ *http.Request, err error) { refuse(w, host, port, err) },
	}
	proxy.ServeHTTP(w, request)
}

// refuse answers a refused or unreachable destination with Kingdom's reason.
func refuse(w http.ResponseWriter, host string, port int, err error) {
	var refusal *Refusal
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

func (p *Proxy) track(connection net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = connection.Close()
		return false
	}
	if p.connections == nil {
		p.connections = map[net.Conn]struct{}{}
	}
	p.connections[connection] = struct{}{}
	return true
}

func (p *Proxy) untrack(connection net.Conn) {
	_ = connection.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.connections, connection)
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
