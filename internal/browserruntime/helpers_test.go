package browserruntime

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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

// testSite is a loopback HTTP server the browser may reach.
type testSite struct {
	port    int
	grant   processguardian.LoopbackPort
	accepts *atomic.Int32
}

func (s testSite) url(path string) string {
	return "http://127.0.0.1:" + strconv.Itoa(s.port) + path
}

// grantedSite serves handler on a reserved port that a browser can be granted.
func grantedSite(t *testing.T, handler http.Handler) testSite {
	t.Helper()
	listener, hold, err := commandsandbox.ReserveLoopbackPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if hold != nil {
		t.Cleanup(func() { _ = hold.Close() })
	}
	site := serveSite(t, listener, handler)
	site.grant = processguardian.LoopbackPort{Port: site.port, Hold: hold}
	return site
}

// otherSite serves handler on a port no browser is granted.
func otherSite(t *testing.T, handler http.Handler) testSite {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return serveSite(t, listener, handler)
}

func serveSite(t *testing.T, listener net.Listener, handler http.Handler) testSite {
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

// launch starts a browser that may reach the given sites and stops it when
// the test ends.
func launch(t *testing.T, launcher Launcher, sites ...testSite) *Browser {
	t.Helper()
	var ports []processguardian.LoopbackPort
	for _, site := range sites {
		ports = append(ports, site.grant)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	browser, err := launcher.Launch(ctx, Options{Dir: filepath.Join(t.TempDir(), "browser"), LoopbackPorts: ports, Persist: noPersist})
	if err != nil {
		t.Fatal(err)
	}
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

// browserProcesses lists the host process IDs of the browser. On Linux the
// browser reports the IDs of its own namespace, so the host processes are
// the ones that run the browser executable.
func browserProcesses(t *testing.T, browser *Browser, executable string) []int {
	t.Helper()
	var pids []int
	if runtime.GOOS == "linux" {
		executable, _ = filepath.EvalSymlinks(executable)
		entries, _ := os.ReadDir("/proc")
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if target, linkErr := os.Readlink(filepath.Join("/proc", entry.Name(), "exe")); err == nil && linkErr == nil && target == executable {
				pids = append(pids, pid)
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
