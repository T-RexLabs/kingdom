//go:build darwin || linux

package processguardian

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"kingdom/internal/commandsandbox"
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

// serveTestServer is a sandboxed program that reports which addresses it
// may listen on, then serves "hello" over HTTP on the last address given
// until it is stopped.
const serveTestServer = `package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func main() {
	addresses := os.Args[1:]
	for _, address := range addresses[:len(addresses)-1] {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			fmt.Println(address, "refused")
			continue
		}
		listener.Close()
		fmt.Println(address, "bound")
	}
	listener, err := net.Listen("tcp", addresses[len(addresses)-1])
	if err != nil {
		fmt.Println("serve:", err)
		os.Exit(1)
	}
	fmt.Println("serving")
	http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "hello") }))
}
`

// buildServeTestServer compiles serveTestServer into folder.
func buildServeTestServer(t *testing.T, folder string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte(serveTestServer), 0o600); err != nil {
		t.Fatal(err)
	}
	server := filepath.Join(folder, "serve-test-server")
	build := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", server, source)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the test server: %v\n%s", err, output)
	}
	return server
}

// startServeTestServer starts the test server in the sandbox with an inbound
// port and returns once it serves, with the lines it printed before.
func startServeTestServer(t *testing.T, runner *Runner, workspace string, port InboundPort, addresses ...string) (Handle, []string) {
	t.Helper()
	server := buildServeTestServer(t, workspace)
	handle, err := runner.Start(t.Context(), Command{
		Path: server, Args: addresses, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: serveTestDirectory(t), HomeDir: serveTestDirectory(t), InboundPort: &port},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	go func() { _, _ = io.Copy(io.Discard, handle.Stderr()) }()
	lines := bufio.NewScanner(handle.Stdout())
	var printed []string
	for lines.Scan() {
		if lines.Text() == "serving" {
			go func() { _, _ = io.Copy(io.Discard, handle.Stdout()) }()
			return handle, printed
		}
		printed = append(printed, lines.Text())
	}
	result, err := handle.Wait(t.Context())
	t.Fatalf("server stopped before serving: printed %q, result %+v, %v", printed, result, err)
	return nil, nil
}

func stopServeTestServer(t *testing.T, handle Handle) {
	t.Helper()
	if err := handle.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if result, err := handle.Wait(t.Context()); err != nil || !result.Quiescent {
		t.Fatalf("stop: result %+v, %v", result, err)
	}
}

// The host reaches a sandboxed server on its inbound port at localhost, as a
// browser does, and on no other port.
func TestSandboxedServerIsReachableOnItsInboundPort(t *testing.T) {
	runner := serveTestRunner(t)
	workspace := serveTestDirectory(t)
	port, socket, err := commandsandbox.ReserveInboundPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	otherPort := other.Addr().(*net.TCPAddr).Port
	_ = other.Close()
	// Vite on current Node listens on ::1 for localhost.
	handle, printed := startServeTestServer(t, runner, workspace, InboundPort{Port: port, Socket: socket},
		net.JoinHostPort("127.0.0.1", strconv.Itoa(otherPort)), net.JoinHostPort("::1", strconv.Itoa(port)))
	defer stopServeTestServer(t, handle)
	if runtime.GOOS == "darwin" && !slices.Equal(printed, []string{"127.0.0.1:" + strconv.Itoa(otherPort) + " refused"}) {
		t.Fatalf("server could listen beyond its port: %q", printed)
	}
	// The host reaches the server as a browser does, at localhost. A
	// client of 127.0.0.1 alone gets no answer on macOS from a server on
	// ::1: the port's hold drops its connection attempt.
	hosts := []string{"localhost"}
	if runtime.GOOS == "linux" {
		hosts = append(hosts, "127.0.0.1")
	}
	client := http.Client{Timeout: 5 * time.Second}
	for _, host := range hosts {
		response, err := client.Get("http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/")
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if string(body) != "hello" {
			t.Fatalf("%s answered %q", host, body)
		}
	}
	if conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(otherPort)), time.Second); err == nil {
		_ = conn.Close()
		t.Fatalf("the host reached the server's other port %d", otherPort)
	}
}

// An inbound port without the socket that owns it refuses the launch: the
// port would be unheld while the command serves it.
func TestSandboxedServerRequiresItsInboundSocket(t *testing.T) {
	runner := serveTestRunner(t)
	workspace := serveTestDirectory(t)
	port, socket, err := commandsandbox.ReserveInboundPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	for name, inbound := range map[string]InboundPort{"missing": {Port: port}, "another port's": {Port: port + 1, Socket: socket}} {
		handle, err := runner.Start(t.Context(), Command{
			Path: "/bin/sh", Args: []string{"-c", "true"}, Dir: workspace,
			Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: serveTestDirectory(t), HomeDir: serveTestDirectory(t), InboundPort: &inbound},
		}, func(context.Context, Ownership) error { return nil })
		if err == nil {
			_, _ = handle.Wait(t.Context())
			t.Errorf("%s socket: the launch was accepted", name)
		}
	}
}
