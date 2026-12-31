// Package browserruntime runs a headless browser inside the process
// guardian's OS sandbox and drives it over the DevTools pipe.
//
// The browser never opens a debugging port: Kingdom talks to it on two pipes
// that it finds at descriptors 3 and 4. The sandbox lets it reach only the
// loopback ports that the launch grants, and the guardian proves that every
// browser process stopped.
package browserruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	// LoopbackPorts are the host loopback ports the browser's pages may
	// reach. The sandbox refuses every other address.
	LoopbackPorts []processguardian.LoopbackPort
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
	process := &guardedProcess{
		runner:  l.Runner,
		persist: options.Persist,
		command: processguardian.Command{
			Path: executable,
			Args: browserFlags(profile),
			Dir:  profile,
			Sandbox: &processguardian.SandboxSpec{
				// The profile is the only folder the browser writes,
				// besides its private home and temporary folders.
				Workspace:      profile,
				ScratchDir:     scratch,
				HomeDir:        home,
				ToolchainRoots: []string{filepath.Dir(executable)},
				LoopbackPorts:  options.LoopbackPorts,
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
func browserFlags(profile string) []string {
	return []string{
		"--remote-debugging-pipe",
		"--no-sandbox",
		"--no-zygote",
		"--user-data-dir=" + profile,
		"--lang=en-US",
		"--no-first-run",
		"--no-default-browser-check",
		"--no-proxy-server",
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
		// Every agent request opens a tab of its own, so a startup page
		// would only cost a renderer.
		"--no-startup-window",
	}
}
