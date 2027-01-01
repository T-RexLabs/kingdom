//go:build darwin || linux

package processguardian

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"kingdom/internal/commandsandbox"
)

// A loopback port grant lets the command reach that host port and no other:
// the listener on another loopback port never sees a connection.
func TestSandboxedCommandReachesOnlyItsLoopbackPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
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
	granted, hold, err := commandsandbox.ReserveLoopbackPort(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer granted.Close()
	if hold != nil {
		defer hold.Close()
	}
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	grantedAccepts, otherAccepts := countAccepts(granted), countAccepts(other)
	grantedPort, otherPort := granted.Addr().(*net.TCPAddr).Port, other.Addr().(*net.TCPAddr).Port

	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const script = `greeting=$( (exec 9<>"/dev/tcp/127.0.0.1/$1" && read -r line <&9 && echo "$line") 2>/dev/null)
[ "$greeting" = hello ] || { echo "granted port $1 answered \"$greeting\""; exit 3; }
(exec 9<>"/dev/tcp/127.0.0.1/$2") 2>/dev/null && { echo "reached port $2"; exit 4; }
echo ok`
	command := Command{
		Path: "/bin/bash", Args: []string{"-c", script, "probe", strconv.Itoa(grantedPort), strconv.Itoa(otherPort)},
		Dir: workspace, Env: []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(),
			LoopbackPorts: []LoopbackPort{{Port: grantedPort, Hold: hold}},
		},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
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
	if err != nil || !result.Quiescent || result.ExitCode != 0 {
		t.Fatalf("command result %+v, output %q, wait error %v", result, output, err)
	}
	if grantedAccepts.Load() == 0 || otherAccepts.Load() != 0 {
		t.Fatalf("accepted connections: granted port %d, other port %d", grantedAccepts.Load(), otherAccepts.Load())
	}
}

// An allowed app's port is reached however the app listens, on 127.0.0.1
// here, with no hold, and another port on this machine stays unreachable.
func TestSandboxedCommandReachesAnAllowedAppPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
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
	app, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	appAccepts, otherAccepts := countAccepts(app), countAccepts(other)
	appPort, otherPort := app.Addr().(*net.TCPAddr).Port, other.Addr().(*net.TCPAddr).Port
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const script = `greeting=$( (exec 9<>"/dev/tcp/127.0.0.1/$1" && read -r line <&9 && echo "$line") 2>/dev/null)
[ "$greeting" = hello ] || { echo "app port $1 answered \"$greeting\""; exit 3; }
(exec 9<>"/dev/tcp/127.0.0.1/$2") 2>/dev/null && { echo "reached port $2"; exit 4; }
echo ok`
	command := Command{
		Path: "/bin/bash", Args: []string{"-c", script, "probe", strconv.Itoa(appPort), strconv.Itoa(otherPort)},
		Dir: workspace, Env: []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), HostPorts: []int{appPort}},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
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
	if err != nil || !result.Quiescent || result.ExitCode != 0 {
		t.Fatalf("command result %+v, output %q, wait error %v", result, output, err)
	}
	if appAccepts.Load() == 0 || otherAccepts.Load() != 0 {
		t.Fatalf("accepted connections: app port %d, other port %d", appAccepts.Load(), otherAccepts.Load())
	}
}

func countAccepts(listener net.Listener) *atomic.Int32 {
	var accepts atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			_, _ = io.WriteString(conn, "hello\n")
			_ = conn.Close()
		}
	}()
	return &accepts
}
