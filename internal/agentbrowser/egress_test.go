package agentbrowser

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"kingdom/internal/loopback"
	"kingdom/internal/testutil"

	"kingdom/internal/netaccess"
)

// destination is a Kingdom listener on both loopback addresses, like a
// preview front: it answers with the Host it saw, and echoes lines on an
// upgraded connection.
func destination(t *testing.T) string {
	t.Helper()
	listeners, port, err := loopback.Listen()
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "echo" {
			conn, buffered, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
			_ = buffered.Flush()
			for line, err := buffered.ReadString('\n'); err == nil; line, err = buffered.ReadString('\n') {
				_, _ = buffered.WriteString(line)
				_ = buffered.Flush()
			}
			return
		}
		_, _ = fmt.Fprintf(w, "host=%s path=%s", r.Host, r.URL.Path)
	})}
	for _, listener := range listeners {
		go func() { _ = server.Serve(listener) }()
	}
	t.Cleanup(func() { _ = server.Close() })
	return "localhost:" + strconv.Itoa(port)
}

type allowList struct {
	mu    sync.Mutex
	hosts map[string]bool
}

func (a *allowList) set(hosts ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hosts = map[string]bool{}
	for _, host := range hosts {
		a.hosts[host] = true
	}
}

func (a *allowList) get() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hosts
}

func openTestEgress(t *testing.T, allowed *allowList) *egress {
	t.Helper()
	return openTestEgressWith(t, allowed, netaccess.Policy{Level: netaccess.Off})
}

func openTestEgressWith(t *testing.T, allowed *allowList, policy netaccess.Policy) *egress {
	t.Helper()
	e, err := openEgress(t.Context(), allowed.get, func() (netaccess.Policy, error) { return policy, nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.close)
	return e
}

func proxied(t *testing.T, e *egress, address string) (int, string) {
	t.Helper()
	proxy, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(e.port))
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	response, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

// The proxy forwards to the run's own addresses with the Host the page
// used, so a dev server's host check and its links work. Under Off it
// refuses every other address with Kingdom's reason.
func TestEgressForwardsOnlyToAllowedHosts(t *testing.T) {
	app, other := destination(t), destination(t)
	allowed := &allowList{}
	allowed.set(app)
	e := openTestEgress(t, allowed)
	if status, body := proxied(t, e, "http://"+app+"/about"); status != http.StatusOK || body != "host="+app+" path=/about" {
		t.Fatalf("allowed host answered %d %q", status, body)
	}
	_, port, _ := net.SplitHostPort(app)
	for _, address := range []string{"http://" + other + "/", "http://127.0.0.1:" + port + "/", "http://example.com/"} {
		if status, body := proxied(t, e, address); status != http.StatusForbidden || !strings.Contains(body, "Kingdom refused") {
			t.Fatalf("%s answered %d %q", address, status, body)
		}
	}
}

// What the run's pages may reach is looked up per request: a preview that
// starts after its browser is reachable at once.
func TestEgressFollowsTheAllowedHosts(t *testing.T) {
	app := destination(t)
	allowed := &allowList{}
	e := openTestEgress(t, allowed)
	if status, _ := proxied(t, e, "http://"+app+"/"); status != http.StatusForbidden {
		t.Fatalf("a host not yet allowed answered %d", status)
	}
	allowed.set(app)
	if status, _ := proxied(t, e, "http://"+app+"/"); status != http.StatusOK {
		t.Fatalf("a newly allowed host answered %d", status)
	}
}

// A request that is not in a proxy's absolute form is refused.
func TestEgressRefusesOtherRequestForms(t *testing.T) {
	app := destination(t)
	allowed := &allowList{}
	allowed.set(app)
	e := openTestEgress(t, allowed)
	response, err := http.Get("http://127.0.0.1:" + strconv.Itoa(e.port) + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("an origin-form request answered %d", response.StatusCode)
	}
}

func connect(t *testing.T, e *egress, host string) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(e.port), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	return conn, reader, response.StatusCode
}

// Beyond Kingdom's own addresses, pages reach what the run's Internet Access
// allows: here an app on this machine the Allowed Hosts list, over plain
// http and through a tunnel, and nothing else.
func TestEgressReachesWhatTheRunAllows(t *testing.T) {
	listed, other := destination(t), destination(t)
	entry, err := netaccess.ParseHost(listed)
	if err != nil {
		t.Fatal(err)
	}
	e := openTestEgressWith(t, &allowList{}, netaccess.Policy{Level: netaccess.Limited, Allowed: []netaccess.Host{entry}})
	if status, body := proxied(t, e, "http://"+listed+"/page"); status != http.StatusOK || body != "host="+listed+" path=/page" {
		t.Fatalf("a listed host answered %d %q", status, body)
	}
	if status, body := proxied(t, e, "http://"+other+"/"); status != http.StatusForbidden || !strings.Contains(body, "add it to Allowed Hosts") {
		t.Fatalf("an unlisted local app answered %d %q", status, body)
	}
	if _, _, status := connect(t, e, listed); status != http.StatusOK {
		t.Fatalf("a tunnel to a listed host answered %d", status)
	}
}

// A browser sends a WebSocket, such as a dev server's hot reload, through
// its proxy as a CONNECT tunnel.
func TestEgressTunnelsToAllowedHosts(t *testing.T) {
	app, other := destination(t), destination(t)
	allowed := &allowList{}
	allowed.set(app)
	e := openTestEgress(t, allowed)
	if _, _, status := connect(t, e, other); status != http.StatusForbidden {
		t.Fatalf("a tunnel to another host answered %d", status)
	}
	conn, reader, status := connect(t, e, app)
	if status != http.StatusOK {
		t.Fatalf("a tunnel to the app answered %d", status)
	}
	_, _ = fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n", app)
	upgraded, err := http.ReadResponse(reader, nil)
	if err != nil || upgraded.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade through the tunnel: %v, %v", upgraded, err)
	}
	_, _ = io.WriteString(conn, "ping\n")
	if line, err := reader.ReadString('\n'); err != nil || line != "ping\n" {
		t.Fatalf("echo %q, %v", line, err)
	}
	// Closing the proxy ends its tunnels.
	e.close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := reader.ReadString('\n'); err == nil {
		t.Fatal("the tunnel outlived its proxy")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the tunnel stayed open after its proxy closed")
	}
}

// A closed proxy stops listening at once, even if its server hadn't taken up
// the listener yet.
func TestEgressStopsListeningWhenClosed(t *testing.T) {
	e, err := openEgress(t.Context(), func() map[string]bool { return nil }, func() (netaccess.Policy, error) { return netaccess.Policy{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	e.close()
	testutil.RequireNotListening(t, e.listener)
}

// A page call's hosts become visits from what the egress decided since the
// call began: Kingdom's own addresses never reach its record, a host that
// never reached the proxy has none, and an earlier call's requests don't
// count.
func TestEgressVisitsAreWhatItDecided(t *testing.T) {
	app, listed, other := destination(t), destination(t), destination(t)
	entry, err := netaccess.ParseHost(listed)
	if err != nil {
		t.Fatal(err)
	}
	allowed := &allowList{}
	allowed.set(app)
	e := openTestEgressWith(t, allowed, netaccess.Policy{Level: netaccess.Limited, Allowed: []netaccess.Host{entry}})
	proxied(t, e, "http://"+other+"/")
	mark := e.mark()
	proxied(t, e, "http://"+app+"/")
	proxied(t, e, "http://"+listed+"/")
	proxied(t, e, "http://"+other+"/")
	visits := e.visits(mark, []string{app, listed, other, "cached.example:443"})
	if len(visits) != 2 || visits[0].Outcome != netaccess.Reached || visits[1].Outcome != netaccess.Refused {
		t.Fatalf("visits = %+v", visits)
	}
}
