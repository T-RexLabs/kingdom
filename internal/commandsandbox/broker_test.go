package commandsandbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const approvedHost = "approved.example"

func TestBrokerConnectsOnlyToPinnedApprovedAddress(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Proxy-Authorization"); got != "" {
			t.Error("proxy credential reached the upstream server")
		}
		fmt.Fprint(w, "approved HTTPS response")
	}))
	defer upstream.Close()
	var lookups, dials atomic.Int32
	var dialer net.Dialer
	broker, proxy := startTestBroker(t, t.Context(), Options{
		AllowedHosts: []string{"Approved.Example."},
		lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != approvedHost {
				t.Errorf("lookup host = %q", host)
			}
			lookups.Add(1)
			return []netip.Addr{netip.MustParseAddr("::ffff:1.1.1.1")}, nil
		},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != "1.1.1.1:443" {
				t.Errorf("dial target = %s %s", network, address)
			}
			dials.Add(1)
			return dialer.DialContext(ctx, "tcp", upstream.Listener.Addr().String())
		},
	})
	defer broker.Close()
	transport := &http.Transport{
		Proxy: http.ProxyURL(proxy),
		// The generated test certificate belongs to local test names. This client
		// uses a synthetic hostname so its SNI has to pass the real proxy rules.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	res, err := client.Get("https://" + approvedHost + "/fixture")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || string(body) != "approved HTTPS response" {
		t.Fatalf("approved response = %d %q %v", res.StatusCode, body, err)
	}
	if lookups.Load() != 1 || dials.Load() != 1 {
		t.Fatalf("lookups = %d, dials = %d", lookups.Load(), dials.Load())
	}
}

func TestBrokerRejectsRedirectOutsideApprovedDestinations(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://unapproved.example/module.zip", http.StatusFound)
	}))
	defer upstream.Close()
	var dials atomic.Int32
	var dialer net.Dialer
	_, proxy := startTestBroker(t, t.Context(), Options{
		AllowedHosts: []string{approvedHost}, lookup: publicLookup,
		dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dials.Add(1)
			return dialer.DialContext(ctx, "tcp", upstream.Listener.Addr().String())
		},
	})
	transport := &http.Transport{
		Proxy:           http.ProxyURL(proxy),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // Local test certificate.
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	response, err := client.Get("https://" + approvedHost + "/module.zip")
	if response != nil {
		_ = response.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "Forbidden") || dials.Load() != 1 {
		t.Fatalf("redirect was not blocked, error = %v, upstream dials = %d", err, dials.Load())
	}
}

func TestBrokerDeniesUnauthorizedRequestsBeforeDial(t *testing.T) {
	var lookups atomic.Int32
	_, proxy := startTestBroker(t, t.Context(), Options{
		AllowedHosts: []string{approvedHost},
		DeniedCIDRs:  []netip.Prefix{netip.MustParsePrefix("1.1.1.0/24")},
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			lookups.Add(1)
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		},
		dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("unapproved destination was dialed")
			return nil, errors.New("unexpected dial")
		},
	})
	for _, tc := range []struct {
		name, method, authority, credential string
		want                                int
	}{
		{"wrong command credential", "CONNECT", approvedHost + ":443", "kingdom:other-command", 407},
		{"other HTTP method", "GET", "/", proxy.User.String(), 405},
		{"different host", "CONNECT", "other.example:443", proxy.User.String(), 403},
		{"subdomain", "CONNECT", "other." + approvedHost + ":443", proxy.User.String(), 403},
		{"different port", "CONNECT", approvedHost + ":80", proxy.User.String(), 403},
		{"IPv4 literal", "CONNECT", "1.1.1.1:443", proxy.User.String(), 403},
		{"IPv6 literal", "CONNECT", "[2606:4700:4700::1111]:443", proxy.User.String(), 403},
		{"global CIDR denial", "CONNECT", approvedHost + ":443", proxy.User.String(), 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := openTestProxy(t, "tcp", proxy.Host, tc.method, tc.authority, tc.credential, tc.want)
			connection.Close()
		})
	}
	if got := lookups.Load(); got != 1 {
		t.Fatalf("DNS queries = %d, want one otherwise approved destination", got)
	}
}

func TestBrokerRequiresPublicAddresses(t *testing.T) {
	for _, address := range []string{
		"0.1.2.3", "10.0.0.1", "100.64.0.1", "invalid address", "127.0.0.1", "169.254.169.254", "192.0.2.1",
		"198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2001::1", "2001:db8::1", "2002::1", "3fff::1",
		"fc00::1", "fe80::1", "ff02::1", "2606:4700:4700::1111%unexpected",
	} {
		t.Run(address, func(t *testing.T) {
			ip, _ := netip.ParseAddr(address)
			if publicAddress(ip) {
				t.Error("accepted a nonpublic address")
			}
			broker := Broker{lookup: func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("1.1.1.1"), ip}, nil
			}}
			if _, err := broker.resolve(t.Context(), approvedHost); err == nil {
				t.Error("accepted a DNS response containing a nonpublic address")
			}
		})
	}
	for _, address := range []string{"1.1.1.1", "::ffff:1.1.1.1", "2606:4700:4700::1111"} {
		if !publicAddress(netip.MustParseAddr(address)) {
			t.Errorf("rejected public address %s", address)
		}
	}
}

func TestBrokerRejectsLocalInterfaceAddresses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resolved netip.Addr
		local    net.Addr
		err      error
	}{
		{"mapped IPv4", netip.MustParseAddr("::ffff:8.8.8.8"), &net.IPNet{IP: net.ParseIP("8.8.8.8"), Mask: net.CIDRMask(24, 32)}, nil},
		{"zoned IPv6", netip.MustParseAddr("2606:4700:4700::1111"), &net.IPAddr{IP: net.ParseIP("2606:4700:4700::1111"), Zone: "interface"}, nil},
		{"enumeration failure", netip.MustParseAddr("8.8.8.8"), nil, errors.New("interfaces unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, proxy := startTestBroker(t, t.Context(), Options{
				AllowedHosts: []string{approvedHost},
				lookup: func(context.Context, string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr("1.1.1.1"), tc.resolved}, nil
				},
				interfaceAddrs: func() ([]net.Addr, error) { return []net.Addr{tc.local}, tc.err },
				dial: func(context.Context, string, string) (net.Conn, error) {
					t.Error("broker dialed after failing local address verification")
					return nil, errors.New("unexpected dial")
				},
			})
			connection := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":443", proxy.User.String(), http.StatusBadGateway)
			_ = connection.Close()
		})
	}
}

func TestBrokerRechecksLocalInterfaceAddressesBeforeDial(t *testing.T) {
	checks := 0
	broker := Broker{
		lookup: publicLookup,
		interfaceAddrs: func() ([]net.Addr, error) {
			checks++
			if checks == 1 {
				return nil, nil
			}
			return []net.Addr{&net.IPAddr{IP: net.ParseIP("1.1.1.1")}}, nil
		},
		dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("broker dialed an address newly assigned to the host")
			return nil, errors.New("unexpected dial")
		},
	}
	addresses, err := broker.resolve(t.Context(), approvedHost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := broker.connect(t.Context(), addresses); err == nil || checks != 2 {
		t.Fatalf("dial check = %v with %d interface enumerations", err, checks)
	}
}

func TestBrokerDeniesPlaintextAndDifferentTLSName(t *testing.T) {
	var dials atomic.Int32
	_, proxy := startTestBroker(t, t.Context(), Options{
		AllowedHosts: []string{approvedHost}, lookup: publicLookup,
		dial: func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			return nil, errors.New("unexpected dial")
		},
	})
	for _, payload := range [][]byte{[]byte("GET / HTTP/1.1\r\n\r\n"), clientHello("other.example"), clientHelloWithECH(approvedHost)} {
		connection := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":443", proxy.User.String(), 200)
		if _, err := connection.Write(payload); err != nil {
			t.Fatal(err)
		}
		if read, err := connection.Read(make([]byte, 1)); read != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("denied tunnel read = %d %v, want EOF", read, err)
		}
		connection.Close()
	}
	if dials.Load() != 0 {
		t.Errorf("unapproved TLS reached upstream dial %d times", dials.Load())
	}
}

func TestBrokerCancellationClosesHijackedConnections(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upstream, remote := net.Pipe()
	defer remote.Close()
	broker, proxy := startTestBroker(t, ctx, Options{
		AllowedHosts: []string{approvedHost}, lookup: publicLookup,
		dial: func(context.Context, string, string) (net.Conn, error) { return upstream, nil },
	})
	client := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":443", proxy.User.String(), 200)
	defer client.Close()
	hello := clientHello(approvedHost)
	if _, err := client.Write(hello); err != nil {
		t.Fatal(err)
	}
	if err := remote.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	received := make([]byte, len(hello))
	if _, err := io.ReadFull(remote, received); err != nil || !bytes.Equal(hello, received) {
		t.Fatalf("approved TLS was not copied to upstream: %v", err)
	}
	cancel()
	for _, connection := range []net.Conn{client, remote} {
		if read, err := connection.Read(make([]byte, 1)); read != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("cancelled tunnel read = %d %v, want EOF", read, err)
		}
	}
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBrokerUnixListenerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux namespace relay uses a Unix socket")
	}
	directory, err := os.MkdirTemp("", "kd-proxy-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	broker, proxy := startTestBroker(t, t.Context(), Options{
		AllowedHosts: []string{approvedHost}, SocketDir: directory,
	})
	if proxy.Host != RelayAddress || broker.SocketPath == "" {
		t.Fatal("Unix proxy did not report the relay endpoint")
	}
	if copy, _, err := broker.DuplicateReservation(); err == nil {
		_ = copy.Close()
		t.Fatal("Unix proxy returned a TCP listener reservation")
	}
	connection := openTestProxy(t, "unix", broker.SocketPath, "CONNECT", approvedHost+":443", "", 407)
	connection.Close()
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(broker.SocketPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("closed proxy socket remains on disk: %v", err)
	}
}

func TestReadApprovedClientHelloAcceptsFragmentation(t *testing.T) {
	full := clientHello(approvedHost)
	hello := full[5:]
	var fragmented []byte
	for _, chunk := range [][]byte{hello[:2], hello[2:20], hello[20:]} {
		fragmented = append(fragmented, tlsRecord(chunk)...)
	}
	reader := bufio.NewReader(bytes.NewReader(append(bytes.Clone(fragmented), 'X')))
	returned, err := readApprovedClientHello(reader, approvedHost)
	if err != nil || !bytes.Equal(returned, fragmented) {
		t.Fatalf("fragmented TLS hello was not preserved: %v", err)
	}
	if next, err := reader.ReadByte(); err != nil || next != 'X' {
		t.Fatalf("TLS parser consumed extra input: %q %v", next, err)
	}
}

func startTestBroker(t *testing.T, ctx context.Context, opts Options) (*Broker, *url.URL) {
	t.Helper()
	if opts.interfaceAddrs == nil {
		opts.interfaceAddrs = func() ([]net.Addr, error) { return nil, nil }
	}
	broker, err := NewBroker(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := broker.Close(); err != nil {
			t.Error(err)
		}
	})
	proxy, err := url.Parse(broker.ProxyURL)
	if err != nil {
		t.Fatal("invalid proxy URL")
	}
	return broker, proxy
}

func openTestProxy(t *testing.T, network, address, method, authority, credential string, want int) net.Conn {
	t.Helper()
	connection, err := net.DialTimeout(network, address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := connection.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		connection.Close()
		t.Fatal(err)
	}
	auth := base64.StdEncoding.EncodeToString([]byte(credential))
	if _, err := fmt.Fprintf(connection, "%s %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", method, authority, approvedHost, auth); err != nil {
		connection.Close()
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: method})
	if err != nil {
		connection.Close()
		t.Fatal(err)
	}
	if want != res.StatusCode {
		connection.Close()
		t.Fatalf("proxy status = %d, want %d", res.StatusCode, want)
	}
	return connection
}

func publicLookup(context.Context, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
}

func clientHello(hostname string) []byte { return makeClientHello(hostname, nil) }

func clientHelloWithECH(hostname string) []byte {
	return makeClientHello(hostname, []byte{0xfe, 0x0d, 0, 1, 0})
}

func makeClientHello(hostname string, extraExtensions []byte) []byte {
	hello := make([]byte, 34)
	hello[0], hello[1] = 3, 3
	hello = append(hello, 0, 0, 2, 0x13, 1, 1, 0)
	serverName := append([]byte{0, 0, byte(len(hostname))}, hostname...)
	serverNameList := append([]byte{0, byte(len(serverName))}, serverName...)
	extensions := append([]byte{0, 0, 0, byte(len(serverNameList))}, serverNameList...)
	extensions = append(extensions, extraExtensions...)
	hello = binary.BigEndian.AppendUint16(hello, uint16(len(extensions)))
	hello = append(hello, extensions...)
	return tlsRecord(append([]byte{1, 0, 0, byte(len(hello))}, hello...))
}

func tlsRecord(payload []byte) []byte {
	record := binary.BigEndian.AppendUint16([]byte{22, 3, 1}, uint16(len(payload)))
	return append(record, payload...)
}
