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

	"kingdom/internal/netaccess"
)

const approvedHost = "approved.example"

// limitedTo is a Limited policy whose Allowed Hosts are entries.
func limitedTo(t *testing.T, entries ...string) netaccess.Policy {
	t.Helper()
	policy := netaccess.Policy{Level: netaccess.Limited}
	for _, entry := range entries {
		host, err := netaccess.ParseHost(entry)
		if err != nil {
			t.Fatal(err)
		}
		policy.Allowed = append(policy.Allowed, host)
	}
	return policy
}

func upstreamDial(t *testing.T, address string, want string) func(context.Context, string, string) (net.Conn, error) {
	var dialer net.Dialer
	return func(ctx context.Context, network, target string) (net.Conn, error) {
		if want != "" && (network != "tcp" || target != want) {
			t.Errorf("dial target = %s %s, want %s", network, target, want)
		}
		return dialer.DialContext(ctx, "tcp", address)
	}
}

func TestBrokerConnectsOnlyToPinnedApprovedAddress(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Proxy-Authorization"); got != "" {
			t.Error("proxy credential reached the upstream server")
		}
		fmt.Fprint(w, "approved HTTPS response")
	}))
	defer upstream.Close()
	var lookups atomic.Int32
	broker, proxy := startTestBroker(t, t.Context(), Options{
		Policy: limitedTo(t, "Approved.Example."),
		dialer: netaccess.Dialer{
			Lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
				if host != approvedHost {
					t.Errorf("lookup host = %q", host)
				}
				lookups.Add(1)
				return []netip.Addr{netip.MustParseAddr("::ffff:1.1.1.1")}, nil
			},
			Dial: upstreamDial(t, upstream.Listener.Addr().String(), "1.1.1.1:443"),
		},
	})
	defer broker.Close()
	client := proxyClient(proxy)
	res, err := client.Get("https://" + approvedHost + "/fixture")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || string(body) != "approved HTTPS response" {
		t.Fatalf("approved response = %d %q %v", res.StatusCode, body, err)
	}
	if lookups.Load() != 1 {
		t.Fatalf("lookups = %d", lookups.Load())
	}
}

func TestBrokerTunnelsToAnyPortOfAnAllowedHost(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "8443") }))
	defer upstream.Close()
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: netaccess.Policy{Level: netaccess.Full},
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: upstreamDial(t, upstream.Listener.Addr().String(), "1.1.1.1:8443")},
	})
	res, err := proxyClient(proxy).Get("https://" + approvedHost + ":8443/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "8443" {
		t.Fatalf("response = %q", body)
	}
}

func TestBrokerForwardsPlainHTTP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credential reached the upstream server")
		}
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "http://unapproved.example/", http.StatusFound)
			return
		}
		fmt.Fprintf(w, "plain %s %s", r.Host, r.URL.Path)
	}))
	defer upstream.Close()
	broker, proxy := startTestBroker(t, t.Context(), Options{
		Policy: limitedTo(t, approvedHost),
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: upstreamDial(t, upstream.Listener.Addr().String(), "1.1.1.1:80")},
	})
	client := proxyClient(proxy)
	res, err := client.Get("http://" + approvedHost + "/page")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "plain "+approvedHost+" /page" {
		t.Fatalf("plain response = %d %q", res.StatusCode, body)
	}
	res, err = client.Get("http://" + approvedHost + "/moved")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "Kingdom refused unapproved.example:80") {
		t.Fatalf("a redirect to a refused host = %d %q", res.StatusCode, body)
	}
	visits := broker.Visits()
	if len(visits) != 2 || visits[0].Host != approvedHost || visits[0].Outcome != netaccess.Reached || visits[0].Requests != 2 ||
		visits[1].Host != "unapproved.example" || visits[1].Outcome != netaccess.Refused || visits[1].Entry != "unapproved.example" {
		t.Fatalf("visits = %+v", visits)
	}
}

func TestBrokerRejectsRedirectOutsideApprovedDestinations(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://unapproved.example/module.zip", http.StatusFound)
	}))
	defer upstream.Close()
	var dials atomic.Int32
	dial := upstreamDial(t, upstream.Listener.Addr().String(), "")
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: limitedTo(t, approvedHost),
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials.Add(1)
			return dial(ctx, network, address)
		}},
	})
	response, err := proxyClient(proxy).Get("https://" + approvedHost + "/module.zip")
	if response != nil {
		_ = response.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "Forbidden") || dials.Load() != 1 {
		t.Fatalf("redirect was not blocked, error = %v, upstream dials = %d", err, dials.Load())
	}
}

func TestBrokerRefusesBeforeDial(t *testing.T) {
	var lookups atomic.Int32
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: limitedTo(t, approvedHost+":443"),
		dialer: netaccess.Dialer{
			Lookup: func(context.Context, string) ([]netip.Addr, error) {
				lookups.Add(1)
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			},
			Dial: func(context.Context, string, string) (net.Conn, error) {
				t.Error("refused destination was dialed")
				return nil, errors.New("unexpected dial")
			},
		},
	})
	for _, tc := range []struct {
		name, method, authority, credential string
		want                                int
	}{
		{"wrong command credential", "CONNECT", approvedHost + ":443", "kingdom:other-command", 407},
		{"not an absolute http address", "GET", "/", proxy.User.String(), 400},
		{"different host", "CONNECT", "other.example:443", proxy.User.String(), 403},
		{"subdomain", "CONNECT", "other." + approvedHost + ":443", proxy.User.String(), 403},
		{"different port", "CONNECT", approvedHost + ":80", proxy.User.String(), 403},
		{"IPv4 literal", "CONNECT", "1.1.1.1:443", proxy.User.String(), 403},
		{"IPv6 literal", "CONNECT", "[2606:4700:4700::1111]:443", proxy.User.String(), 403},
		{"link-local answer", "CONNECT", approvedHost + ":443", proxy.User.String(), 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := openTestProxy(t, "tcp", proxy.Host, tc.method, tc.authority, tc.credential, tc.want)
			connection.Close()
		})
	}
	if got := lookups.Load(); got != 1 {
		t.Fatalf("DNS queries = %d, want one for the listed destination", got)
	}
}

func TestBrokerRefusesThisMachineUnlessListed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		local net.Addr
		err   error
		want  int
	}{
		{"mapped IPv4", &net.IPNet{IP: net.ParseIP("8.8.8.8"), Mask: net.CIDRMask(24, 32)}, nil, http.StatusForbidden},
		{"enumeration failure", nil, errors.New("interfaces unavailable"), http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, proxy := startTestBroker(t, t.Context(), Options{
				Policy: netaccess.Policy{Level: netaccess.Full},
				dialer: netaccess.Dialer{
					Lookup: func(context.Context, string) ([]netip.Addr, error) {
						return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("::ffff:8.8.8.8")}, nil
					},
					InterfaceAddrs: func() ([]net.Addr, error) { return []net.Addr{tc.local}, tc.err },
					Dial: func(context.Context, string, string) (net.Conn, error) {
						t.Error("broker dialed after failing local address verification")
						return nil, errors.New("unexpected dial")
					},
				},
			})
			connection := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":443", proxy.User.String(), tc.want)
			_ = connection.Close()
		})
	}
}

// A registry under Limited is reached only by TLS that names it.
func TestBrokerDeniesADifferentTLSName(t *testing.T) {
	var dials atomic.Int32
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: netaccess.Policy{Level: netaccess.Limited},
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			return nil, errors.New("unexpected dial")
		}},
	})
	for _, payload := range [][]byte{clientHello("other.example"), clientHelloWithECH("registry.npmjs.org")} {
		connection := openTestProxy(t, "tcp", proxy.Host, "CONNECT", "registry.npmjs.org:443", proxy.User.String(), 200)
		if _, err := connection.Write(payload); err != nil {
			t.Fatal(err)
		}
		if read, err := connection.Read(make([]byte, 1)); read != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("denied tunnel read = %d %v, want EOF", read, err)
		}
		connection.Close()
	}
	if dials.Load() != 0 {
		t.Errorf("a different TLS name reached upstream dial %d times", dials.Load())
	}
}

func TestBrokerTunnelsOtherProtocols(t *testing.T) {
	upstream, remote := net.Pipe()
	defer remote.Close()
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: limitedTo(t, approvedHost),
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(context.Context, string, string) (net.Conn, error) { return upstream, nil }},
	})
	client := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":9418", proxy.User.String(), 200)
	defer client.Close()
	request := []byte("0032git-upload-pack /project.git\x00host=approved.example\x00")
	if _, err := client.Write(request); err != nil {
		t.Fatal(err)
	}
	if err := remote.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	received := make([]byte, len(request))
	if _, err := io.ReadFull(remote, received); err != nil || !bytes.Equal(received, request) {
		t.Fatalf("a non-TLS tunnel was not copied upstream: %q %v", received, err)
	}
}

func TestBrokerTunnelsTLSToAnAddressUnderFull(t *testing.T) {
	upstream, remote := net.Pipe()
	defer remote.Close()
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: netaccess.Policy{Level: netaccess.Full},
		dialer: netaccess.Dialer{Dial: func(context.Context, string, string) (net.Conn, error) { return upstream, nil }},
	})
	client := openTestProxy(t, "tcp", proxy.Host, "CONNECT", "1.1.1.1:443", proxy.User.String(), 200)
	defer client.Close()
	hello := clientHello("")
	if _, err := client.Write(hello); err != nil {
		t.Fatal(err)
	}
	if err := remote.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(remote, make([]byte, len(hello))); err != nil {
		t.Fatalf("TLS to an address was not forwarded: %v", err)
	}
}

func TestNewBrokerRefusesOff(t *testing.T) {
	if broker, err := NewBroker(t.Context(), Options{Policy: netaccess.Policy{Level: netaccess.Off}}); err == nil {
		_ = broker.Close()
		t.Fatal("a command whose Internet Access is Off got a proxy")
	}
}

func TestBrokerCancellationClosesHijackedConnections(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upstream, remote := net.Pipe()
	defer remote.Close()
	broker, proxy := startTestBroker(t, ctx, Options{
		Policy: limitedTo(t, approvedHost),
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(context.Context, string, string) (net.Conn, error) { return upstream, nil }},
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
		Policy: limitedTo(t, approvedHost), SocketDir: directory,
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
	if opts.dialer.InterfaceAddrs == nil {
		opts.dialer.InterfaceAddrs = func() ([]net.Addr, error) { return nil, nil }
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

func proxyClient(proxy *url.URL) *http.Client {
	transport := &http.Transport{
		Proxy: http.ProxyURL(proxy),
		// The generated test certificate belongs to local test names. This client
		// uses a synthetic hostname so its SNI has to pass the real proxy rules.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	return &http.Client{Transport: transport, Timeout: 3 * time.Second}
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

// Under Limited, a tunnel to a host that isn't listed must be TLS naming that
// host: a plain request through a registry's shared front end could name any
// site it serves.
func TestBrokerRefusesAPlainTunnelToAnUnlistedHostUnderLimited(t *testing.T) {
	upstream, remote := net.Pipe()
	defer remote.Close()
	var dials atomic.Int32
	_, proxy := startTestBroker(t, t.Context(), Options{
		Policy: netaccess.Policy{Level: netaccess.Limited},
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			return upstream, nil
		}},
	})
	client := openTestProxy(t, "tcp", proxy.Host, "CONNECT", "registry.npmjs.org:80", proxy.User.String(), 200)
	defer client.Close()
	if _, err := client.Write([]byte("GET / HTTP/1.1\r\nHost: refused.example\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	if read, err := client.Read(make([]byte, 1)); read != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("a plain tunnel to a registry read %d %v, want EOF", read, err)
	}
	if dials.Load() != 0 {
		t.Fatal("a plain tunnel to an unlisted host reached upstream")
	}
}

// A listed host and Full tunnel at once, so a protocol whose server speaks
// first, such as MySQL or SMTP, works.
func TestBrokerTunnelsAtOnceWhenTheServerSpeaksFirst(t *testing.T) {
	for name, policy := range map[string]netaccess.Policy{"listed": limitedTo(t, approvedHost), "full": {Level: netaccess.Full}} {
		t.Run(name, func(t *testing.T) {
			upstream, remote := net.Pipe()
			defer remote.Close()
			_, proxy := startTestBroker(t, t.Context(), Options{
				Policy: policy,
				dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(context.Context, string, string) (net.Conn, error) { return upstream, nil }},
			})
			client := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":3306", proxy.User.String(), 200)
			defer client.Close()
			go func() { _, _ = remote.Write([]byte("greeting")) }()
			if err := client.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			greeting := make([]byte, len("greeting"))
			if _, err := io.ReadFull(client, greeting); err != nil || string(greeting) != "greeting" {
				t.Fatalf("the server's greeting never arrived: %q %v", greeting, err)
			}
		})
	}
}

// A tunnel records what became of its host: reached, refused by name, or
// refused at the TLS check.
func TestBrokerRecordsTunnelOutcomes(t *testing.T) {
	upstream, remote := net.Pipe()
	defer remote.Close()
	broker, proxy := startTestBroker(t, t.Context(), Options{
		Policy: limitedTo(t, approvedHost),
		dialer: netaccess.Dialer{Lookup: publicLookup, Dial: func(context.Context, string, string) (net.Conn, error) { return upstream, nil }},
	})
	openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":443", proxy.User.String(), 200).Close()
	openTestProxy(t, "tcp", proxy.Host, "CONNECT", "refused.example:443", proxy.User.String(), 403).Close()
	plain := openTestProxy(t, "tcp", proxy.Host, "CONNECT", "registry.npmjs.org:80", proxy.User.String(), 200)
	_, _ = plain.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	_, _ = plain.Read(make([]byte, 1))
	plain.Close()
	deadline := time.Now().Add(3 * time.Second)
	for len(broker.Visits()) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := map[string]netaccess.Outcome{}
	for _, visit := range broker.Visits() {
		got[visit.Host] = visit.Outcome
	}
	if got[approvedHost] != netaccess.Reached || got["refused.example"] != netaccess.Refused || got["registry.npmjs.org"] != netaccess.Refused {
		t.Fatalf("tunnel outcomes = %+v", broker.Visits())
	}
}
