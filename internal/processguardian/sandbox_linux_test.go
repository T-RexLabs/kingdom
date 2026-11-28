package processguardian

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLinuxSandboxPlanUsesScopedWorkspaceMounts(t *testing.T) {
	workspace := t.TempDir()
	state := filepath.Join(workspace, ".kingdom")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, payload, err := linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace, Env: []string{"TERM=dumb", "OPENAI_API_KEY=provider-key", "KINGDOM_PROCESS_INSTANCE=host-token"},
		Sandbox: &SandboxSpec{Workspace: workspace, ProtectedPaths: []string{state}},
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, "\x00")
	for _, expected := range [][]string{
		{"--bind", workspace, workspace},
		{"--tmpfs", state, "--remount-ro", state},
		{"--unshare-pid"},
		{"--unshare-net"},
		{"--ro-bind", executable, linuxSandboxInit},
	} {
		if !strings.Contains(joined, strings.Join(expected, "\x00")) {
			t.Errorf("missing Bubblewrap settings %v", expected)
		}
	}
	if payload.Dir != workspace || !slices.Contains(payload.Env, "TERM=dumb") {
		t.Fatalf("unexpected shell payload: %+v", payload)
	}
	for _, entry := range payload.Env {
		if strings.Contains(entry, "provider-key") || strings.Contains(entry, "host-token") {
			t.Fatalf("shell received a host credential: %s", entry)
		}
	}
}

func TestLinuxSandboxRejectsWorkspaceHardlinkToHostFile(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "host-file")
	if err := os.WriteFile(host, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(host, filepath.Join(workspace, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := linuxWorkspaceMasks(workspace, nil); err == nil || !strings.Contains(err.Error(), "hard link outside") {
		t.Fatalf("expected an error for the workspace alias: %v", err)
	}
}

func TestLinuxSandboxRejectsProtectedSystemPaths(t *testing.T) {
	workspace := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ProtectedPaths: []string{"/usr/kingdom-private-state"}},
	})
	if err == nil || !strings.Contains(err.Error(), "overlaps protected path") {
		t.Fatalf("expected a read-only mount refusal for protected system path: %v", err)
	}
}

func TestLinuxSandboxKeepsTemporaryDirectoryPrivate(t *testing.T) {
	workspace := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ToolchainRoots: []string{"/tmp"}},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot replace the private /tmp directory") {
		t.Fatalf("expected rejection of a toolchain mount over private scratch: %v", err)
	}
}

func TestLinuxSandboxPinsAncestorsOfProtectedPaths(t *testing.T) {
	workspace := t.TempDir()
	parent := filepath.Join(workspace, "nested")
	protected := filepath.Join(parent, "reserved")
	if err := os.MkdirAll(protected, 0o700); err != nil {
		t.Fatal(err)
	}
	args, err := linuxWorkspaceMasks(workspace, []string{protected})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--bind", parent, parent, "--tmpfs", protected, "--remount-ro", protected}
	if !slices.Equal(args, want) {
		t.Fatalf("mount arguments %q, want %q", args, want)
	}
}

func TestLinuxSandboxCompletionMarkers(t *testing.T) {
	for _, test := range []struct{ marker, failure string }{
		{string(linuxSandboxComplete), ""},
		{string(linuxSandboxDescendantLeak), "provider_descendant_leak"},
		{"", "sandbox_completion_unproved"},
		{"?", "sandbox_completion_unproved"},
	} {
		if code, _ := linuxSandboxTerminalFailure(strings.NewReader(test.marker)); code != test.failure {
			t.Errorf("terminal marker %q gave %q, want %q", test.marker, code, test.failure)
		}
	}
}

func TestLinuxSandboxProxyRelay(t *testing.T) {
	broker, err := net.Listen("unix", filepath.Join(t.TempDir(), "broker"))
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	go func() {
		conn, err := broker.Accept()
		if err == nil {
			defer conn.Close()
			buf := make([]byte, 4)
			if _, err := io.ReadFull(conn, buf); err == nil {
				_, _ = conn.Write(append([]byte("echo "), buf...))
			}
		}
	}()
	host, child, err := linuxSandboxSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(host, child)
	relay, err := linuxRelayConn(child)
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go sendLinuxProxyConnections(listener, relay)
	go forwardLinuxSandboxProxy(host, broker.Addr().String())
	conn, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(conn)
	if err != nil || string(response) != "echo ping" {
		t.Fatalf("relay response %q, error %v", response, err)
	}
}

func TestLinuxBubblewrapIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(ctx); err != nil {
		path, executableErr := bubblewrapExecutable()
		if executableErr != nil {
			t.Skipf("Bubblewrap is unavailable: %v", executableErr)
		}
		baseProbe := exec.CommandContext(ctx, path, "--unshare-user", "--unshare-pid", "--unshare-net", "--ro-bind", "/", "/", "--", "/bin/true")
		if output, probeErr := baseProbe.CombinedOutput(); probeErr != nil {
			t.Skipf("host cannot launch a Bubblewrap namespace: %v, %s", probeErr, output)
		}
		t.Fatalf("Kingdom Bubblewrap startup failed on a namespace-capable host: %v", err)
	}
	workspace := t.TempDir()
	host := filepath.Join(t.TempDir(), "host-file")
	state := filepath.Join(workspace, ".kingdom")
	for _, path := range []string{host, state} {
		if err := os.WriteFile(path, []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf(
		"test ! -r %s && test ! -s %s && ! (echo denied > %s) && echo workspace > result || exit 23; (sleep 1; touch leaked) & echo done",
		shellQuote(host), shellQuote(state), shellQuote(state),
	)
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", script}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), ProtectedPaths: []string{state}},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Stdout().Close()
	defer handle.Stderr().Close()
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(ctx)
	if err != nil || !result.Quiescent || !result.Forced || result.FailureCode != "provider_descendant_leak" || result.ExitCode != 0 || string(output) != "done\n" {
		t.Fatalf("sandbox result %+v, stdout %q, error %v", result, output, err)
	}
	if !ManagedProcessAbsent(result.ChildPID, result.TreeID, result.ChildIdentityToken, result.TreeIdentityToken) {
		t.Fatal("namespace process remains after quiescence")
	}
	if got, err := os.ReadFile(filepath.Join(workspace, "result")); err != nil || string(got) != "workspace\n" {
		t.Fatalf("workspace result %q, error %v", got, err)
	}
	if got, err := os.ReadFile(state); err != nil || string(got) != "private" {
		t.Fatalf("protected file %q, error %v", got, err)
	}
	time.Sleep(1050 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(workspace, "leaked")); !os.IsNotExist(err) {
		t.Fatalf("background process survived sandbox: %v", err)
	}
}
