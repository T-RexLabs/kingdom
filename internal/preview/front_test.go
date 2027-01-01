//go:build darwin || linux

package preview

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/testutil"
)

// startReady starts the fixture's preview and waits until it serves.
func (f *previewFixture) startReady(t *testing.T) Status {
	t.Helper()
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	return f.waitFor(t, StateReady)
}

func request(t *testing.T, method, address, host, path string, header http.Header) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+address+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	for name, values := range header {
		req.Header[name] = values
	}
	client := http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func frontHost(t *testing.T, status Status) string {
	t.Helper()
	parsed, err := url.Parse(status.URL)
	if err != nil || parsed.Hostname() != "localhost" {
		t.Fatalf("preview URL %q", status.URL)
	}
	return parsed.Host
}

func body(t *testing.T, response *http.Response) string {
	t.Helper()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The front serves the app and the bridge at its own host, and refuses any
// other name a page could rebind to this computer.
func TestFrontServesOnlyItsOwnHost(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	host := frontHost(t, ready)
	address := "127.0.0.1:" + strings.TrimPrefix(host, "localhost:")
	if got := body(t, request(t, "GET", address, host, "/", nil)); got != "hello" {
		t.Fatalf("the app answered %q", got)
	}
	if response := request(t, "GET", address, "attacker.example:80", "/", nil); response.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("another host got %d", response.StatusCode)
	}
	script := request(t, "GET", address, host, bridgePath, nil)
	if text := body(t, script); script.StatusCode != http.StatusOK || !strings.Contains(text, `"`+testUIOrigin+`"`) {
		t.Fatalf("bridge %d:\n%s", script.StatusCode, text)
	}
}

// The app's pages get the bridge with a length that fits; other responses
// pass as they are.
func TestFrontAddsTheBridgeToPages(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	page := get(t, ready.URL+"page")
	if want := "<!doctype html><html><head>" + bridgeTag + "<title>App</title></head><body>hello</body></html>"; page != want {
		t.Fatalf("page %q, want %q", page, want)
	}
	if text := get(t, ready.URL); text != "hello" {
		t.Fatalf("plain text became %q", text)
	}
}

// A streamed response arrives as the app sends it, not when it ends.
func TestFrontStreams(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	response, err := http.Get(ready.URL + "stream")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	started := time.Now()
	line, err := bufio.NewReader(response.Body).ReadString('\n')
	if err != nil || line != "first\n" || time.Since(started) > 2*time.Second {
		t.Fatalf("first line %q after %s: %v", line, time.Since(started), err)
	}
}

// openSocket upgrades a connection through the front, as an HMR client does.
func openSocket(t *testing.T, status Status) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	host := frontHost(t, status)
	conn, err := net.Dial("tcp", "127.0.0.1:"+strings.TrimPrefix(host, "localhost:"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n", host)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn, reader, response.StatusCode
}

// An upgraded connection reaches the app and carries both ways.
func TestFrontPassesUpgrades(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	conn, reader, code := openSocket(t, f.startReady(t))
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade got %d", code)
	}
	fmt.Fprint(conn, "ping\n")
	if echo, err := reader.ReadString('\n'); err != nil || echo != "ping\n" {
		t.Fatalf("echo %q: %v", echo, err)
	}
}

func (f *previewFixture) pauseIdle(t *testing.T) Status {
	t.Helper()
	f.startReady(t)
	f.manager.touchForTest(t, 400*time.Millisecond)
	return f.waitFor(t, StatePaused)
}

// Opening a paused preview starts it again and serves the request once it
// answers, at the same address.
func TestFrontWakesAPausedPreview(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	paused := f.pauseIdle(t)
	f.manager.setIdleForTest(t, time.Hour)
	if text := get(t, paused.URL); text != "hello" {
		t.Fatalf("the woken preview answered %q", text)
	}
	if status := f.manager.Status("run_1"); status.State != StateReady || status.URL != paused.URL {
		t.Fatalf("after the request %+v", status)
	}
}

// A socket reconnecting to a paused preview, as an HMR client does at once
// when its server goes, does not wake it: an open tab is not someone
// viewing.
func TestFrontUpgradeDoesNotWakeAPausedPreview(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	paused := f.pauseIdle(t)
	if _, _, code := openSocket(t, paused); code != http.StatusServiceUnavailable {
		t.Fatalf("upgrade on a paused preview got %d", code)
	}
	time.Sleep(200 * time.Millisecond)
	if status := f.manager.Status("run_1"); status.State != StatePaused {
		t.Fatalf("the upgrade woke the preview: %+v", status)
	}
}

// A stopped or crashed preview answers with a page that says so, and stays
// as it is: only Kingdom starts it again.
func TestFrontLeavesStoppedAndCrashedPreviews(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	if _, err := f.manager.Stop(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(ready.URL)
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, response)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "Preview Stopped") {
		t.Fatalf("stopped preview answered %d:\n%s", response.StatusCode, page)
	}
	if status := f.manager.Status("run_1"); status.State != StateStopped {
		t.Fatalf("the request started the preview: %+v", status)
	}

	crashing := newPreviewFixture(t, serveDeclaration("exit", ""))
	if _, err := crashing.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	crashed := crashing.waitFor(t, StateCrashed)
	response, err = http.Get(crashed.URL)
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, response)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable || !strings.Contains(page, "Preview Crashed") {
		t.Fatalf("crashed preview answered %d:\n%s", response.StatusCode, page)
	}
}

// Requests count as viewing: a preview someone keeps using in a tab of its
// own does not pause, and pauses once they stop.
func TestFrontRequestsKeepAPreviewAwake(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	f.manager.touchForTest(t, 600*time.Millisecond)
	for range 8 {
		time.Sleep(200 * time.Millisecond)
		get(t, ready.URL)
	}
	if status := f.manager.Status("run_1"); status.State != StateReady {
		t.Fatalf("a preview in use paused: %+v", status)
	}
	f.waitFor(t, StatePaused)
}

// An open upgraded connection is not a viewer: a tab left open still pauses.
func TestFrontOpenSocketDoesNotHoldAPreview(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	if _, _, code := openSocket(t, ready); code != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade got %d", code)
	}
	f.manager.touchForTest(t, 400*time.Millisecond)
	f.waitFor(t, StatePaused)
}

// The address stays the same across a restart.
func TestFrontAddressSurvivesARestart(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	ready := f.startReady(t)
	if _, err := f.manager.Restart(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	again := f.waitFor(t, StateReady)
	if again.URL != ready.URL || get(t, again.URL) != "hello" {
		t.Fatalf("restart moved the preview from %s to %s", ready.URL, again.URL)
	}
}

// touchForTest shortens the idle timeout of the running preview and arms it
// again, as a request would.
func (m *Manager) touchForTest(t *testing.T, timeout time.Duration) {
	t.Helper()
	m.setIdleForTest(t, timeout).touch(m)
}

// setIdleForTest sets the idle timeout under the preview's lock, where the
// timer reads it.
func (m *Manager) setIdleForTest(t *testing.T, timeout time.Duration) *preview {
	t.Helper()
	p, err := m.preview("run_1")
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	m.cfg.IdleTimeout = timeout
	p.mu.Unlock()
	return p
}

// A run declares a preview once its folder holds a kingdom.yaml file.
func TestPreviewDeclaredFollowsKingdomYAML(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	if declared, err := f.manager.Declared(t.Context(), "run_1"); err != nil || !declared {
		t.Fatalf("declared %v, %v", declared, err)
	}
	if err := os.Remove(filepath.Join(f.runs.folder, DeclarationFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(f.runs.folder, DeclarationFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if declared, err := f.manager.Declared(t.Context(), "run_1"); err != nil || declared {
		t.Fatalf("a folder named kingdom.yaml declared %v, %v", declared, err)
	}
}

// Only someone opening the app wakes it: a document load, a click from
// another page, or a client that is no browser. A paused app's scripts and
// other sites' subresources leave it paused.
func TestFrontWakesOnlyForSomeoneOpeningTheApp(t *testing.T) {
	for _, c := range []struct {
		name   string
		header http.Header
		wakes  bool
	}{
		{"no browser", http.Header{}, true},
		{"socket without fetch metadata", http.Header{"Upgrade": {"websocket"}}, false},
		{"reload or typed address", http.Header{"Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Site": {"none"}}, true},
		{"link inside the app", http.Header{"Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Site": {"same-origin"}}, true},
		{"Open in New Tab from Kingdom", http.Header{"Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Site": {"cross-site"}, "Sec-Fetch-User": {"?1"}}, true},
		{"another site's script navigating", http.Header{"Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Site": {"cross-site"}}, false},
		{"another site's image", http.Header{"Sec-Fetch-Mode": {"no-cors"}, "Sec-Fetch-Site": {"cross-site"}}, false},
		{"the app's HMR event stream", http.Header{"Sec-Fetch-Mode": {"cors"}, "Sec-Fetch-Site": {"same-origin"}}, false},
		{"the app's HMR socket", http.Header{"Sec-Fetch-Mode": {"websocket"}, "Sec-Fetch-Site": {"same-origin"}, "Upgrade": {"websocket"}}, false},
	} {
		r := &http.Request{Header: c.header}
		if got := opensThePage(r); got != c.wakes {
			t.Errorf("%s: wakes %v, want %v", c.name, got, c.wakes)
		}
	}
}

// A closed front stops listening at once, even on an address its server hadn't
// taken up yet.
func TestFrontStopsListeningWhenClosed(t *testing.T) {
	m := &Manager{}
	f, err := m.openFront(&preview{runID: "run-closed"})
	if err != nil {
		t.Fatal(err)
	}
	f.close()
	testutil.RequireNotListening(t, f.listeners...)
}
