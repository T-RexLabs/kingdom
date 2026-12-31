//go:build darwin || linux

package processguardian

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"kingdom/internal/browserinstall"
)

// chromiumProbePage writes the rendered width of the same text in the
// default sans-serif and monospace fonts into the page, which --dump-dom
// prints. They differ only when the browser finds the system's fonts.
const chromiumProbePage = `data:text/html,<div style="white-space:nowrap"><span id=s style="font:48px sans-serif">Kingdom Agents 123</span></div>` +
	`<div style="white-space:nowrap"><span id=m style="font:48px monospace">Kingdom Agents 123</span></div>` +
	`<script>const width = id => Math.round(document.getElementById(id).getBoundingClientRect().width);` +
	`document.title = "sans=" + width("s") + " mono=" + width("m")</script>`

// The pinned Chromium starts in the sandbox and renders with the system's
// fonts. macOS needs the browser's own rendezvous service; Linux needs the
// font configuration.
func TestSandboxedChromiumRendersWithSystemFonts(t *testing.T) {
	cache := os.Getenv("KINGDOM_TEST_BROWSER_CACHE")
	if cache == "" {
		t.Skip("set KINGDOM_TEST_BROWSER_CACHE to run the sandbox with the pinned browser")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	installation, err := browserinstall.Install(ctx, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer installation.Close()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(ctx); err != nil {
		if runtime.GOOS == "darwin" || os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") == "1" {
			t.Fatal(err)
		}
		t.Skipf("native sandbox is unavailable: %v", err)
	}
	profile, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	executable, err := filepath.EvalSymlinks(installation.Executable)
	if err != nil {
		t.Fatal(err)
	}
	command := Command{
		Path: executable,
		Args: []string{"--no-sandbox", "--no-zygote", "--disable-dev-shm-usage", "--user-data-dir=" + profile, "--dump-dom", chromiumProbePage},
		Dir:  profile, Env: []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{Workspace: profile, ScratchDir: scratch, HomeDir: t.TempDir(), ToolchainRoots: []string{filepath.Dir(executable)}, Chromium: true},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	stderr := make(chan []byte, 1)
	go func() { output, _ := io.ReadAll(handle.Stderr()); stderr <- output }()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(ctx)
	if err != nil || !result.Quiescent || result.ExitCode != 0 {
		t.Fatalf("browser result %+v, wait error %v, output:\n%s", result, err, <-stderr)
	}
	widths := regexp.MustCompile(`<title>sans=(\d+) mono=(\d+)</title>`).FindStringSubmatch(string(output))
	if widths == nil {
		t.Fatalf("the page did not render, output:\n%s\n%s", output, <-stderr)
	}
	if widths[1] == widths[2] || strings.HasPrefix(widths[1], "0") {
		t.Fatalf("sans-serif and monospace render alike (%s, %s px): the browser found no system fonts", widths[1], widths[2])
	}
	t.Logf("sans-serif %s px, monospace %s px", widths[1], widths[2])
}
