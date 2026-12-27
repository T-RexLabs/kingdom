//go:build darwin || linux

package processguardian

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// serveTestRunner is a runner whose native sandbox works, or the test is
// skipped where the sandbox may be missing.
func serveTestRunner(t *testing.T) *Runner {
	t.Helper()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(t.Context()); err != nil {
		if runtime.GOOS == "darwin" || os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") == "1" {
			t.Fatal(err)
		}
		t.Skipf("native sandbox is unavailable: %v", err)
	}
	return runner
}

// serveTestDirectory is an empty folder by its resolved path, as the
// sandbox requires.
func serveTestDirectory(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// runServeTestCommand runs script in the sandbox and returns its output and
// result.
func runServeTestCommand(t *testing.T, runner *Runner, workspace string, sandbox *SandboxSpec, script string, args ...string) (string, Result) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	sandbox.Workspace = workspace
	if sandbox.ScratchDir == "" {
		sandbox.ScratchDir = serveTestDirectory(t)
	}
	if sandbox.HomeDir == "" {
		sandbox.HomeDir = serveTestDirectory(t)
	}
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: append([]string{"-c", script, "serve-test"}, args...), Dir: workspace,
		Env: []string{"PATH=/usr/bin:/bin"}, Sandbox: sandbox,
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	go func() { _, _ = io.Copy(io.Discard, handle.Stderr()) }()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return string(output), result
}

// A read-only workspace takes writes only in the folders it names, at any
// depth, and in the command's scratch and home.
func TestReadOnlyWorkspaceWritesOnlyItsNamedFolders(t *testing.T) {
	runner := serveTestRunner(t)
	workspace := serveTestDirectory(t)
	for _, folder := range []string{"src", "node_modules", "web/node_modules"} {
		if err := os.MkdirAll(filepath.Join(workspace, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workspace, "src", "app.js"), []byte("source\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const script = `echo changed > src/app.js 2>/dev/null && echo "wrote src/app.js"
echo new > src/new.js 2>/dev/null && echo "created src/new.js"
mkdir lib 2>/dev/null && echo "created lib"
rm src/app.js 2>/dev/null && echo "removed src/app.js"
echo dep > node_modules/dep.js || echo "node_modules refused"
mkdir -p web/node_modules/pkg && echo dep > web/node_modules/pkg/index.js || echo "web/node_modules refused"
echo temp > "$TMPDIR/temp" || echo "scratch refused"
echo home > "$HOME/home" || echo "home refused"
echo done`
	output, result := runServeTestCommand(t, runner, workspace, &SandboxSpec{
		ReadOnlyWorkspace: true, WritableNames: []string{"node_modules", ".next"},
	}, script)
	if output != "done\n" || result.ExitCode != 0 || !result.Quiescent {
		t.Fatalf("output %q, result %+v", output, result)
	}
	if content, err := os.ReadFile(filepath.Join(workspace, "src", "app.js")); err != nil || string(content) != "source\n" {
		t.Fatalf("src/app.js = %q, %v", content, err)
	}
	for _, path := range []string{"node_modules/dep.js", "web/node_modules/pkg/index.js"} {
		if content, err := os.ReadFile(filepath.Join(workspace, path)); err != nil || string(content) != "dep\n" {
			t.Fatalf("%s = %q, %v", path, content, err)
		}
	}
}

// A command gets its own variables besides the sandbox's, and none of them
// can replace one the sandbox sets.
func TestSandboxVariablesReachTheCommandWithoutReplacingTheSandboxs(t *testing.T) {
	runner := serveTestRunner(t)
	workspace := serveTestDirectory(t)
	output, result := runServeTestCommand(t, runner, workspace, &SandboxSpec{Variables: []string{"PORT=4173", "GREETING=hello world"}}, `printf '%s %s' "$PORT" "$GREETING"`)
	if output != "4173 hello world" || result.ExitCode != 0 {
		t.Fatalf("output %q, result %+v", output, result)
	}
	for _, variable := range []string{"HOME=/tmp", "PATH=/tmp", "TMPDIR=/tmp"} {
		handle, err := runner.Start(t.Context(), Command{
			Path: "/bin/sh", Args: []string{"-c", "echo ran"}, Dir: workspace,
			Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: serveTestDirectory(t), HomeDir: serveTestDirectory(t), Variables: []string{variable}},
		}, func(context.Context, Ownership) error { return nil })
		if err == nil {
			_, _ = handle.Wait(t.Context())
		}
		if err == nil || !strings.Contains(err.Error(), "set by the sandbox") {
			t.Errorf("%s: launch error %v, want a refusal", variable, err)
		}
	}
}
