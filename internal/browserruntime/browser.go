// Package browserruntime runs a headless browser inside the process
// guardian's OS sandbox and drives it over the DevTools pipe.
//
// The browser never opens a debugging port: Kingdom talks to it on two pipes
// that it finds at descriptors 3 and 4. Its only way out is a forward proxy
// Kingdom runs on one loopback port: the sandbox refuses every other address,
// and the browser sends every request there, loopback ones included. The
// guardian proves that every browser process stopped.
package browserruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"

	"kingdom/internal/browserinstall"
	"kingdom/internal/processguardian"
)

// closeGrace is how long a closing browser has to exit before the guardian
// stops its processes.
const closeGrace = 5 * time.Second

// ErrStopped reports a browser that has stopped or is stopping.
var ErrStopped = errors.New("the browser has stopped")

// Launcher starts browsers through the process guardian.
type Launcher struct {
	Runner *processguardian.Runner
	// Executable is the installed chrome-headless-shell. Its folder is the
	// only one the sandbox lets the browser read besides the system's.
	Executable string
}

// Options describe one browser.
type Options struct {
	// Dir is the browser's own folder. It must be absent or empty: the
	// launch creates a fresh profile and scratch folder in it.
	Dir string
	// Proxy is the forward proxy on 127.0.0.1 through which the browser
	// sends every request; it decides what the pages may reach. Without
	// one, the browser reaches nothing.
	Proxy *processguardian.LoopbackPort
	// Persist records the guardian's ownership durably before the browser
	// runs.
	Persist processguardian.PersistOwnership
}

// Browser is one running browser. It is safe for concurrent use; each agent
// request works in a tab of its own.
type Browser struct {
	// root is the chromedp context that owns the browser process.
	root        context.Context
	cancelRoot  context.CancelFunc
	cancelAlloc context.CancelFunc
	process     *guardedProcess
	stopOnce    sync.Once
}

// Launch starts a browser and waits until it answers on the pipe.
func (l Launcher) Launch(ctx context.Context, options Options) (*Browser, error) {
	if runtime.GOOS == "windows" {
		return nil, browserinstall.ErrUnsupported
	}
	if l.Runner == nil || !filepath.IsAbs(l.Executable) {
		return nil, errors.New("a browser launch needs a guardian runner and an absolute executable")
	}
	if options.Persist == nil {
		return nil, errors.New("a browser launch needs a durable ownership record")
	}
	if !filepath.IsAbs(options.Dir) {
		return nil, errors.New("the browser folder must be an absolute path")
	}
	profile, scratch, home, err := prepareDir(options.Dir)
	if err != nil {
		return nil, err
	}
	// The sandbox grants canonical paths only.
	executable, err := filepath.EvalSymlinks(l.Executable)
	if err != nil {
		return nil, fmt.Errorf("resolve the browser executable: %w", err)
	}
	var ports []processguardian.LoopbackPort
	if options.Proxy != nil {
		ports = []processguardian.LoopbackPort{*options.Proxy}
	}
	process := &guardedProcess{
		runner:  l.Runner,
		persist: options.Persist,
		command: processguardian.Command{
			Path: executable,
			Args: browserFlags(profile, options.Proxy),
			Dir:  profile,
			Sandbox: &processguardian.SandboxSpec{
				// The profile is the only folder the browser writes,
				// besides its private home and temporary folders.
				Workspace:      profile,
				ScratchDir:     scratch,
				HomeDir:        home,
				ToolchainRoots: []string{filepath.Dir(executable)},
				LoopbackPorts:  ports,
				Chromium:       true,
			},
		},
		done: make(chan struct{}),
	}
	// The browser outlives the launch request, so only the start is bound
	// to ctx.
	allocCtx, cancelAlloc := chromedp.NewAllocatorContext(context.WithoutCancel(ctx), process)
	root, cancelRoot := chromedp.NewContext(allocCtx)
	b := &Browser{root: root, cancelRoot: cancelRoot, cancelAlloc: cancelAlloc, process: process}
	abandon := context.AfterFunc(ctx, cancelAlloc)
	// The first call starts the browser; it opens no tab.
	_, err = chromedp.CallBrowser(root, cdpbrowser.GetVersion, cdp.Empty{})
	if !abandon() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), closeGrace+time.Minute)
		defer cancel()
		_, stopErr := b.Stop(stopCtx)
		return nil, errors.Join(fmt.Errorf("start the browser: %w", err), stopErr)
	}
	return b, nil
}

// prepareDir creates the browser's profile and scratch folders in an absent
// or empty dir, and returns their canonical paths.
func prepareDir(dir string) (profile, scratch, home string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", fmt.Errorf("prepare the browser folder: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", "", fmt.Errorf("read the browser folder: %w", err)
	}
	if len(entries) > 0 {
		return "", "", "", fmt.Errorf("the browser folder %s is not empty", dir)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve the browser folder: %w", err)
	}
	profile, scratch, home = filepath.Join(dir, "profile"), filepath.Join(dir, "scratch"), filepath.Join(dir, "home")
	for _, folder := range []string{profile, scratch, home} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			return "", "", "", fmt.Errorf("prepare the browser folder: %w", err)
		}
	}
	return profile, scratch, home, nil
}

// Done is closed once every browser process has stopped, whether Stop ended
// the browser or it exited on its own.
func (b *Browser) Done() <-chan struct{} { return b.process.done }

// Stop closes the browser and returns the guardian's proof that all of its
// processes stopped. A browser that does not close within closeGrace is
// stopped by the guardian. Calling Stop again returns the same proof; ctx
// bounds only the wait.
func (b *Browser) Stop(ctx context.Context) (processguardian.Result, error) {
	b.stopOnce.Do(func() {
		// Browser.close lets the browser end its own processes. It may exit
		// before it answers, so the error does not matter: the guardian's
		// proof decides.
		if !b.stopped() {
			closeCtx, cancel := context.WithTimeout(b.root, closeGrace)
			_, _ = chromedp.CallBrowser(closeCtx, cdpbrowser.Close, cdp.Empty{})
			cancel()
		}
		b.cancelRoot()
		b.cancelAlloc()
		b.process.abandon()
	})
	select {
	case <-b.process.done:
		return b.process.result, b.process.err
	case <-ctx.Done():
		return processguardian.Result{}, ctx.Err()
	}
}

// stopped reports whether the browser has stopped or is stopping.
func (b *Browser) stopped() bool {
	select {
	case <-b.process.done:
		return true
	default:
		return b.root.Err() != nil
	}
}

// browserFlags start a headless browser with no background traffic. The OS
// sandbox is the boundary, so Chromium's own sandbox is off: it cannot nest
// inside Seatbelt or a user namespace without privileges. Without the zygote
// the browser starts its helpers itself and waits for them when it exits, so
// none outlives it.
func browserFlags(profile string, proxy *processguardian.LoopbackPort) []string {
	// The sandbox lets the browser open IPv4 sockets only, so the proxy is
	// named by its IPv4 address. "<-loopback>" drops Chromium's rule that
	// loopback addresses bypass a proxy, so localhost goes there too.
	network := []string{"--no-proxy-server"}
	if proxy != nil {
		network = []string{"--proxy-server=http://127.0.0.1:" + strconv.Itoa(proxy.Port), "--proxy-bypass-list=<-loopback>"}
	}
	return append(network,
		"--remote-debugging-pipe",
		"--no-sandbox",
		"--no-zygote",
		"--user-data-dir="+profile,
		"--lang=en-US",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
		"--disable-default-apps",
		"--disable-extensions",
		"--disable-breakpad",
		"--disable-crash-reporter",
		"--disable-dev-shm-usage",
		"--disable-features=Translate,MediaRouter,OptimizationHints,AutofillServerCommunication",
		"--metrics-recording-only",
		"--password-store=basic",
		"--use-mock-keychain",
		"--mute-audio",
		"--hide-scrollbars",
		"--force-color-profile=srgb",
		// Each agent opens a tab of its own, so a startup page
		// would only cost a renderer.
		"--no-startup-window",
	)
}
