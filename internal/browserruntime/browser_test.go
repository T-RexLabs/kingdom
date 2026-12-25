//go:build darwin || linux

package browserruntime

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"kingdom/internal/processguardian"
)

func TestLaunchNeedsARunnerAnExecutableAndOwnership(t *testing.T) {
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, test := range map[string]struct {
		launcher Launcher
		options  Options
	}{
		"no runner":           {Launcher{Executable: "/bin/sh"}, Options{Dir: dir, Persist: noPersist}},
		"relative executable": {Launcher{Runner: runner, Executable: "chrome"}, Options{Dir: dir, Persist: noPersist}},
		"no ownership record": {Launcher{Runner: runner, Executable: "/bin/sh"}, Options{Dir: dir}},
		"relative folder":     {Launcher{Runner: runner, Executable: "/bin/sh"}, Options{Dir: "browser", Persist: noPersist}},
	} {
		if _, err := test.launcher.Launch(t.Context(), test.options); err == nil {
			t.Fatalf("%s: the launch was accepted", name)
		}
	}
}

// A browser starts with no page: each agent request opens its own tab.
func TestLaunchOpensNoPage(t *testing.T) {
	browser := launch(t, testLauncher(t))
	targets, err := chromedp.Targets(browser.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.Type == "page" {
			t.Fatalf("the browser started with a page: %+v", target)
		}
	}
}

// The browser reaches the port it was granted. The OS refuses every other
// port, so that listener never sees a connection.
func TestBrowserReachesOnlyItsGrantedPort(t *testing.T) {
	launcher := testLauncher(t)
	granted := grantedSite(t, htmlHandler(`<title>Granted</title><p>hello</p>`))
	other := otherSite(t, htmlHandler(`<title>Other</title>`))
	started := time.Now()
	browser := launch(t, launcher, granted)
	t.Logf("launch %v", time.Since(started).Round(time.Millisecond))
	tab := newTab(t, browser)
	if err := tab.Navigate(t.Context(), granted.url("/")); err != nil {
		t.Fatal(err)
	}
	if title, err := chromedp.Run(tab.ctx, chromedp.Title()); err != nil || title != "Granted" {
		t.Fatalf("title = %q, %v", title, err)
	}
	if err := tab.Navigate(t.Context(), other.url("/")); err == nil {
		t.Fatal("the browser loaded a port it was not granted")
	} else {
		t.Logf("ungranted port: %v", err)
	}
	if accepts := other.accepts.Load(); accepts != 0 {
		t.Fatalf("the ungranted port accepted %d connections", accepts)
	}
}

func TestNavigateAcceptsOnlyWebAddresses(t *testing.T) {
	launcher := testLauncher(t)
	tab := newTab(t, launch(t, launcher))
	for _, address := range []string{"file:///etc/passwd", "chrome://version", "javascript:alert(1)", "data:text/html,hi", "127.0.0.1:80"} {
		if err := tab.Navigate(t.Context(), address); err == nil {
			t.Fatalf("Navigate accepted %q", address)
		}
	}
}

// Tabs never share cookies or storage, so parallel agents never see each
// other's sessions.
func TestTabsAreIsolated(t *testing.T) {
	launcher := testLauncher(t)
	site := grantedSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "first", Path: "/"})
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Site</title>`))
	}))
	browser := launch(t, launcher, site)
	first, second := newTab(t, browser), newTab(t, browser)
	if err := first.Navigate(t.Context(), site.url("/login")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(first.ctx, chromedp.Evaluate[any](`localStorage.setItem("owner", "first")`)); err != nil {
		t.Fatal(err)
	}
	if err := second.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	state := `document.cookie + "|" + (localStorage.getItem("owner") || "")`
	if got, err := chromedp.Run(second.ctx, chromedp.Evaluate[string](state)); err != nil || got != "|" {
		t.Fatalf("the second tab sees %q, %v", got, err)
	}
	if got, err := chromedp.Run(first.ctx, chromedp.Evaluate[string](state)); err != nil || got != "session=first|first" {
		t.Fatalf("the first tab sees %q, %v", got, err)
	}
}

func TestDownloadsAreDenied(t *testing.T) {
	const payload = "kingdom-download-payload"
	launcher := testLauncher(t)
	site := grantedSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file" {
			w.Header().Set("Content-Disposition", `attachment; filename="report.txt"`)
			_, _ = w.Write([]byte(payload))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<a id="file" href="/file" download>Report</a>`))
	}))
	dir := filepath.Join(t.TempDir(), "browser")
	browser, err := launcher.Launch(t.Context(), Options{Dir: dir, LoopbackPorts: []processguardian.LoopbackPort{site.grant}, Persist: noPersist})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Stop(context.Background())
	tab := newTab(t, browser)
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(tab.ctx, chromedp.Evaluate[any](`document.getElementById("file").click()`)); err != nil {
		t.Fatal(err)
	}
	_ = tab.Navigate(t.Context(), site.url("/file"))
	time.Sleep(time.Second)
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte(payload)) {
			t.Errorf("the download was saved at %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Stop closes the browser and returns the guardian's proof that every
// browser process stopped, without forcing any of them.
func TestStopProvesTheBrowserStopped(t *testing.T) {
	launcher := testLauncher(t)
	site := grantedSite(t, htmlHandler(`<title>Site</title>`))
	browser := launch(t, launcher, site)
	tab := newTab(t, browser)
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	pids := browserProcesses(t, browser, launcher.Executable)
	t.Logf("%d browser processes, %d MB resident", len(pids), residentKB(pids)/1024)
	started := time.Now()
	result, err := browser.Stop(t.Context())
	if err != nil || !result.Quiescent || result.Forced || result.FailureCode != "" || result.EvidenceSHA256 == "" {
		t.Fatalf("the browser did not stop cleanly with proof: %+v, %v", result, err)
	}
	t.Logf("stop %v", time.Since(started).Round(time.Millisecond))
	for _, pid := range pids {
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("browser process %d is still alive: %v", pid, err)
		}
	}
	select {
	case <-browser.Done():
	default:
		t.Fatal("Done is open after Stop")
	}
	if again, err := browser.Stop(t.Context()); err != nil || again.EvidenceSHA256 != result.EvidenceSHA256 {
		t.Fatalf("a second Stop = %+v, %v", again, err)
	}
	if _, err := browser.NewTab(t.Context()); err == nil {
		t.Fatal("a stopped browser opened a tab")
	}
}

// A browser that dies on its own is reported through Done, and Stop still
// returns the guardian's proof.
func TestDoneReportsABrowserThatExited(t *testing.T) {
	launcher := testLauncher(t)
	browser := launch(t, launcher)
	pids := browserProcesses(t, browser, launcher.Executable)
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	select {
	case <-browser.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("Done stayed open after the browser was killed")
	}
	result, err := browser.Stop(t.Context())
	if err != nil || !result.Quiescent {
		t.Fatalf("Stop after an exit = %+v, %v", result, err)
	}
	if _, err := browser.NewTab(t.Context()); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("NewTab after an exit = %v", err)
	}
}

// Close ends an action that would otherwise never finish, such as loading a
// page whose server never answers.
func TestCloseEndsARunningAction(t *testing.T) {
	launcher := testLauncher(t)
	release := make(chan struct{})
	defer close(release)
	site := grantedSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	tab := newTab(t, launch(t, launcher, site))
	navigated := make(chan error, 1)
	go func() { navigated <- tab.Navigate(context.Background(), site.url("/")) }()
	time.Sleep(300 * time.Millisecond)
	if err := tab.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-navigated:
		if err == nil {
			t.Fatal("the navigation succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end the navigation")
	}
}
