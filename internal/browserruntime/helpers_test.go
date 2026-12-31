package browserruntime

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/systeminfo"
	"github.com/chromedp/chromedp"

	"kingdom/internal/browserinstall"
	"kingdom/internal/commandsandbox"
	"kingdom/internal/processguardian"
)

// The real-browser tests install the pinned browser into this folder. make
// test-sandbox sets it; without it they skip.
const cacheEnv = "KINGDOM_TEST_BROWSER_CACHE"

func TestMain(m *testing.M) {
	if exitCode, handled := processguardian.DispatchHiddenMode(os.Args); handled {
		os.Exit(exitCode)
	}
	os.Exit(m.Run())
}

// testSite is a loopback HTTP server.
type testSite struct {
	port    int
	accepts *atomic.Int32
}

func (s testSite) host() string { return "127.0.0.1:" + strconv.Itoa(s.port) }

func (s testSite) url(path string) string { return "http://" + s.host() + path }

// site serves handler on a loopback port. A browser reaches it only when
// its launch lets the test proxy forward to it.
func site(t *testing.T, handler http.Handler) testSite {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var accepts atomic.Int32
	server := &http.Server{Handler: handler, ConnState: func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepts.Add(1)
		}
	}}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return testSite{port: listener.Addr().(*net.TCPAddr).Port, accepts: &accepts}
}

// testProxy is the forward proxy a test browser sends its requests to. It
// forwards to the allowed sites only, and counts what it refused.
type testProxy struct {
	grant   processguardian.LoopbackPort
	refused *atomic.Int32
}

func newTestProxy(t *testing.T, allowed ...testSite) testProxy {
	t.Helper()
	listener, hold, err := commandsandbox.ReserveLoopbackPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if hold != nil {
		t.Cleanup(func() { _ = hold.Close() })
	}
	hosts := map[string]bool{}
	for _, site := range allowed {
		hosts[site.host()] = true
	}
	var refused atomic.Int32
	forward := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.URL.Scheme, r.Out.URL.Host = "http", r.In.URL.Host
		r.Out.Host = r.In.Host
	}}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect || !r.URL.IsAbs() || !hosts[r.URL.Host] {
			refused.Add(1)
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		forward.ServeHTTP(w, r)
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return testProxy{grant: processguardian.LoopbackPort{Port: listener.Addr().(*net.TCPAddr).Port, Hold: hold}, refused: &refused}
}

func htmlHandler(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	})
}

// testLauncher installs the pinned browser and returns a launcher whose
// guardian keeps its evidence in a temporary folder.
func testLauncher(t *testing.T) Launcher {
	t.Helper()
	cache := os.Getenv(cacheEnv)
	if cache == "" {
		t.Skipf("set %s to run the pinned browser", cacheEnv)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	installation, err := browserinstall.Install(ctx, cache)
	if errors.Is(err, browserinstall.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = installation.Close() })
	executable := installation.Executable
	if err := browserinstall.CheckLibraries(ctx, executable); err != nil {
		t.Fatal(err)
	}
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir(), CancelGrace: 2 * time.Second, CancelForce: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(ctx); err != nil {
		t.Fatal(err)
	}
	return Launcher{Runner: runner, Executable: executable}
}

func noPersist(context.Context, processguardian.Ownership) error { return nil }

// launch starts a browser that may reach the given sites through a test
// proxy, and stops it when the test ends.
func launch(t *testing.T, launcher Launcher, sites ...testSite) *Browser {
	t.Helper()
	proxy := newTestProxy(t, sites...)
	return launchWith(t, launcher, Options{Dir: filepath.Join(t.TempDir(), "browser"), Proxy: &proxy.grant, Persist: noPersist})
}

func launchWith(t *testing.T, launcher Launcher, options Options) *Browser {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	browser, err := launcher.Launch(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	browserDirs.Store(browser, options.Dir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = browser.Stop(ctx)
	})
	return browser
}

func newTab(t *testing.T, browser *Browser) *Tab {
	t.Helper()
	tab, err := browser.NewTab(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tab.Close() })
	return tab
}

// browserDirs remembers each test browser's folder, by browser.
var browserDirs sync.Map

// browserProcesses lists the host process IDs of the browser. On Linux the
// browser reports the IDs of its own namespace, so the host processes are
// the browser process that uses this browser's profile and its descendants:
// other packages' tests run browsers of the same executable at the same time.
func browserProcesses(t *testing.T, browser *Browser, executable string) []int {
	t.Helper()
	var pids []int
	if runtime.GOOS == "linux" {
		dir, ok := browserDirs.Load(browser)
		if !ok {
			t.Fatal("the browser was not launched through launchWith")
		}
		resolved, err := filepath.EvalSymlinks(dir.(string))
		if err != nil {
			t.Fatal(err)
		}
		profile := "--user-data-dir=" + filepath.Join(resolved, "profile")
		executable, _ = filepath.EvalSymlinks(executable)
		parents := map[int]int{}
		root := 0
		entries, _ := os.ReadDir("/proc")
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			if target, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe")); err != nil || target != executable {
				continue
			}
			stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
			if err != nil {
				continue
			}
			// The parent follows the command name, which ends at the last ")".
			fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
			if len(fields) > 1 {
				parents[pid], _ = strconv.Atoi(fields[1])
			}
			if command, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline")); err == nil && slices.Contains(strings.Split(string(command), "\x00"), profile) && root == 0 {
				root = pid
			}
		}
		for pid := range parents {
			for ancestor := pid; ancestor != 0; ancestor = parents[ancestor] {
				if ancestor == root {
					pids = append(pids, pid)
					break
				}
			}
		}
	} else {
		info, err := chromedp.CallBrowser(browser.root, systeminfo.GetProcessInfo, cdp.Empty{})
		if err != nil {
			t.Fatal(err)
		}
		for _, process := range info.ProcessInfo {
			pids = append(pids, int(process.ID))
		}
	}
	if len(pids) == 0 {
		t.Fatal("found no browser processes")
	}
	return pids
}

// residentKB sums the resident memory of the processes. Shared pages count
// once per process.
func residentKB(pids []int) int {
	total := 0
	for _, pid := range pids {
		output, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
		if err == nil {
			kb, _ := strconv.Atoi(strings.TrimSpace(string(output)))
			total += kb
		}
	}
	return total
}
