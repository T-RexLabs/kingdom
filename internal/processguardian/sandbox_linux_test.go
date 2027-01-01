package processguardian

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/netaccess"
	"kingdom/internal/testutil"
)

func TestLinuxSandboxPlanUsesScopedWorkspaceMounts(t *testing.T) {
	workspace, scratch, home := t.TempDir(), t.TempDir(), t.TempDir()
	state := filepath.Join(workspace, ".kingdom")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, payload, files, err := linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace, Env: []string{"TERM=dumb", "GOFLAGS=-buildvcs=true", "OPENAI_API_KEY=provider-key", "KINGDOM_PROCESS_INSTANCE=host-token"},
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home, ProtectedPaths: []string{state}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(files...)
	joined := strings.Join(args, "\x00")
	for _, expected := range [][]string{
		{"--bind-fd", "9", workspace},
		{"--tmpfs", state, "--remount-ro", state},
		{"--unshare-pid"},
		{"--perms", "01777", "--tmpfs", "/tmp"},
		{"--bind", home, linuxSandboxHome, "--bind", scratch, linuxSandboxTemporary},
		{"--unshare-net"},
		{"--ro-bind-try", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/pki/tls/certs/ca-bundle.crt"},
		{"--ro-bind-try", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem"},
		{"--ro-bind", executable, linuxSandboxInit},
	} {
		if !strings.Contains(joined, strings.Join(expected, "\x00")) {
			t.Errorf("missing Bubblewrap settings %v", expected)
		}
	}
	if payload.Dir != workspace || !slices.Contains(payload.Env, "TERM=dumb") || !slices.Contains(payload.Env, "GOFLAGS=-buildvcs=false") ||
		!slices.Contains(payload.Env, "HOME="+linuxSandboxHome) || !slices.Contains(payload.Env, "XDG_RUNTIME_DIR="+linuxSandboxHome+"/.runtime") {
		t.Fatalf("unexpected shell payload: %+v", payload)
	}
	for _, entry := range payload.Env {
		if strings.Contains(entry, "provider-key") || strings.Contains(entry, "host-token") {
			t.Fatalf("shell received a host credential: %s", entry)
		}
		if entry == "GOFLAGS=-buildvcs=true" {
			t.Fatalf("shell received host GOFLAGS: %s", entry)
		}
	}
}

func TestLinuxSandboxPlanSearchesTheGivenPathFirst(t *testing.T) {
	workspace, scratch := t.TempDir(), t.TempDir()
	tools, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, state := filepath.Join(tools, "bin"), filepath.Join(tools, "var")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	args, payload, files, err := linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ToolchainRoots: []string{tools}, Path: []string{bin, "/usr/bin"}, HiddenPaths: []string{state}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(files...)
	if !strings.Contains(strings.Join(args, "\x00"), strings.Join([]string{"--ro-bind", tools, tools}, "\x00")) {
		t.Error("the toolchain root is not mounted read-only")
	}
	if !strings.Contains(strings.Join(args, "\x00"), strings.Join([]string{"--ro-bind", tools, tools, "--tmpfs", state, "--remount-ro", state}, "\x00")) {
		t.Error("the hidden folder is not masked after its root is mounted")
	}
	if want := "PATH=" + bin + ":/usr/bin:/usr/local/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin"; !slices.Contains(payload.Env, want) {
		t.Errorf("want %q in %q", want, payload.Env)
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
	rootFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	if _, err := linuxWorkspaceMasks(rootFile, workspace, workspace, &SandboxSpec{}); err == nil || !strings.Contains(err.Error(), "hard link outside") {
		t.Fatalf("expected an error for the workspace alias: %v", err)
	}
}

// A project can have its OpenCode configuration as a link. Only a path that the
// operator protects must be something a mask can cover.
func TestLinuxSandboxAcceptsLinksWithReservedNames(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode.json", "app/opencode.jsonc"} {
		if err := os.Symlink("config.json", filepath.Join(workspace, name)); err != nil {
			t.Fatal(err)
		}
	}
	masked := filepath.Join(workspace, "app", "opencode.json")
	if err := os.WriteFile(masked, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	rootFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	link := filepath.Join(workspace, "opencode.json")
	spec := SandboxSpec{ProtectedPaths: []string{link}, ReservedNames: []string{"opencode.json", "opencode.jsonc"}}
	layout, err := linuxWorkspaceMasks(rootFile, workspace, workspace, &spec)
	args := layout.masks
	if want := []string{"--ro-bind", "/dev/null", masked}; err != nil || !slices.Equal(args, want) {
		t.Fatalf("masks=%q err=%v, want %q", args, err, want)
	}
	spec.ConfiguredProtectedPaths = []string{link}
	if _, err := linuxWorkspaceMasks(rootFile, workspace, workspace, &spec); err == nil {
		t.Fatal("a protected path was left without a mask")
	}
}

func TestLinuxSandboxRejectsProtectedSystemPaths(t *testing.T) {
	workspace, scratch := t.TempDir(), t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ProtectedPaths: []string{"/usr/kingdom-private-state"}},
	})
	if err == nil || !strings.Contains(err.Error(), "overlaps protected path") {
		t.Fatalf("expected a read-only mount refusal for protected system path: %v", err)
	}
}

func TestLinuxSandboxKeepsTemporaryDirectoryPrivate(t *testing.T) {
	workspace, scratch := t.TempDir(), t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = linuxSandboxPlan(executable, Command{
		Path: "/bin/sh", Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ToolchainRoots: []string{"/tmp"}},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot replace the private /tmp directory") {
		t.Fatalf("expected rejection of a toolchain mount over private scratch: %v", err)
	}
}

func TestLinuxSandboxPinsAncestorsOfProtectedPaths(t *testing.T) {
	workspace := t.TempDir()
	parent := filepath.Join(workspace, "nested")
	protected := filepath.Join(parent, ".GiT")
	if err := os.MkdirAll(protected, 0o700); err != nil {
		t.Fatal(err)
	}
	rootFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	if err := unix.Mkfifo(filepath.Join(protected, "socket-like-input"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := &SandboxSpec{ReservedNames: []string{".git"}}
	layout, err := linuxWorkspaceMasks(rootFile, workspace, workspace, spec)
	args, pins := layout.masks, layout.pins
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--tmpfs", protected, "--remount-ro", protected}
	if !slices.Equal(args, want) || !slices.Equal(pins, []string{parent}) {
		t.Fatalf("mount arguments %q, pins %q, want %q and %q", args, pins, want, parent)
	}
	if _, err := linuxWorkspaceMasks(rootFile, workspace, protected, spec); err == nil || !strings.Contains(err.Error(), "inside a protected workspace path") {
		t.Fatalf("expected protected command directory to block admission: %v", err)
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

// One relay serves the broker and every granted port: each namespace
// listener tags its connections with the index of its host target.
func TestLinuxSandboxRelayTargets(t *testing.T) {
	echo := func(listener net.Listener, name string) {
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				buf := make([]byte, 4)
				if _, err := io.ReadFull(conn, buf); err == nil {
					_, _ = conn.Write(append([]byte(name+" "), buf...))
				}
				_ = conn.Close()
			}
		}()
	}
	broker, err := net.Listen("unix", filepath.Join(t.TempDir(), "broker"))
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	echo(broker, "broker")
	port, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	echo(port, "port")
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
	go serveLinuxSandboxRelay(host, []linuxRelayTarget{
		{network: "unix", address: broker.Addr().String()},
		{network: "tcp4", address: port.Addr().String()},
	}, nil)
	for index, want := range []string{"broker ping", "port ping"} {
		listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go sendLinuxRelayConnections(listener, relay, byte(index))
		conn, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.WriteString(conn, "ping"); err != nil {
			t.Fatal(err)
		}
		response, err := io.ReadAll(conn)
		_ = conn.Close()
		if err != nil || string(response) != want {
			t.Fatalf("relay %d response %q, error %v, want %q", index, response, err, want)
		}
	}
}

func TestLinuxBubblewrapIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, ctx, runner)
	if err := probeSandboxProxy(ctx, runner.executable); err != nil {
		t.Fatalf("Kingdom Bubblewrap proxy relay failed: %v", err)
	}
	workspace := t.TempDir()
	host := filepath.Join(t.TempDir(), "host-file")
	state := filepath.Join(workspace, "nested", "OpEnCoDe.JsOn")
	if err := os.Mkdir(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{host, state} {
		if err := os.WriteFile(path, []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Links with a reserved name are left as they are and lead nowhere new.
	for link, target := range map[string]string{"opencode.json": host, "link/opencode.json": state} {
		link = filepath.Join(workspace, link)
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf(
		"test \"$GOFLAGS\" = '-buildvcs=false' && test ! -r %s && test ! -s %s && ! (echo denied > %s) && test ! -r opencode.json && test ! -s link/opencode.json && ! (echo denied > link/opencode.json) && echo workspace > result || exit 23; (sleep 1; touch leaked) & echo done",
		shellQuote(host), shellQuote(state), shellQuote(state),
	)
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", script}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), ReservedNames: []string{"opencode.json"}},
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

// Debian and Fedora reach common programs such as awk, cc, ld, and go through
// links in /etc/alternatives.
func TestLinuxBubblewrapRunsAlternatives(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, ctx, runner)
	links, err := filepath.Glob("/usr/bin/*")
	if err != nil {
		t.Fatal(err)
	}
	program := slices.IndexFunc(links, func(link string) bool {
		target, err := os.Readlink(link)
		if err != nil || filepath.Dir(target) != "/etc/alternatives" {
			return false
		}
		resolved, err := filepath.EvalSymlinks(link)
		return err == nil && withinLinuxRoot("/usr", resolved)
	})
	if program < 0 {
		t.Skip("this distribution has no alternatives")
	}
	workspace := t.TempDir()
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", `test -x "$1" && ! touch /etc/alternatives/new 2>/dev/null`, "sh", links[program]}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 {
		t.Fatalf("%s is unavailable or its link is writable: %+v, error %v", links[program], result, err)
	}
}

// Where nsswitch resolves hosts only from files and DNS, as on Ubuntu,
// localhost resolves only through /etc/hosts.
func TestLinuxSandboxResolvesLocalhost(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, ctx, runner)
	hosts, err := os.ReadFile("/etc/hosts")
	if err != nil {
		t.Skipf("this host has no /etc/hosts: %v", err)
	}
	if _, err := exec.LookPath("getent"); err != nil {
		t.Skip("this host has no getent")
	}
	workspace := t.TempDir()
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", `test "$(cat /etc/hosts)" = "$1" && getent hosts localhost | grep -Eq '^(127\.|::1[[:space:]])'`, "sh", strings.TrimRight(string(hosts), "\n")}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 {
		t.Fatalf("the sandbox does not read the host's /etc/hosts or resolve localhost: exit code %d, error %v", result.ExitCode, err)
	}
}

func TestLinuxBubblewrapCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const grace = 400 * time.Millisecond
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: grace})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, ctx, runner)
	for _, test := range []struct {
		name         string
		trap         string
		ownerEOF     bool
		waitForGrace bool
		cleanup      bool
	}{
		{name: "explicit cancellation delivers TERM", trap: "trap ': > cleaned; exit 0' TERM", cleanup: true},
		{name: "explicit cancellation has a deadline", trap: "trap '' TERM", waitForGrace: true},
		{name: "owner EOF tears down without TERM", trap: "trap ': > cleaned; exit 0' TERM", ownerEOF: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			workspace := t.TempDir()
			h, err := runner.Start(ctx, Command{
				Path: "/bin/sh", Dir: workspace,
				// Use builtins so readiness identifies the process that will
				// handle TERM, with no pending foreground fork to race it.
				Args:    []string{"-c", test.trap + "; echo ready; while :; do :; done"},
				Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()},
			}, func(context.Context, Ownership) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer h.Stdout().Close()
			defer h.Stderr().Close()
			defer h.Cancel(context.Background())
			if ready, err := bufio.NewReader(h.Stdout()).ReadString('\n'); err != nil || ready != "ready\n" {
				t.Fatalf("workload readiness %q, error %v", ready, err)
			}
			started := time.Now()
			if test.ownerEOF {
				if err := h.(*handle).control.Close(); err != nil {
					t.Fatal(err)
				}
			} else if err := h.Cancel(ctx); err != nil {
				t.Fatal(err)
			}
			result, err := h.Wait(ctx)
			if err != nil || !result.Forced || !result.Quiescent || result.FailureCode != "provider_cancelled" {
				t.Fatalf("sandbox result %+v, error %v", result, err)
			}
			if test.waitForGrace && time.Since(started) < grace {
				t.Fatal("sandbox terminated before cancellation grace expired")
			}
			_, err = os.Stat(filepath.Join(workspace, "cleaned"))
			if (test.cleanup && err != nil) || (!test.cleanup && !os.IsNotExist(err)) {
				t.Fatalf("cleanup marker check returned %v, want present %t, sandbox result %+v", err, test.cleanup, result)
			}
		})
	}
}

// Linux ends a command with its guardian. After Kingdom and the guardian are
// killed there is nothing left to stop, and Kingdom only proves it.
func TestLinuxOrphanedCommandEndsWithItsGuardian(t *testing.T) {
	const ownerFlag = "KINGDOM_TEST_LINUX_OWNER"
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, t.Context(), runner)
	if os.Getenv(ownerFlag) == "1" {
		workspace := t.TempDir()
		h, err := runner.Start(t.Context(), Command{
			Path: "/bin/sh", Dir: workspace, Args: []string{"-c", "echo ready; (setsid sleep 60 &); exec sleep 60"},
			Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()},
		}, func(context.Context, Ownership) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if ready, err := bufio.NewReader(h.Stdout()).ReadString('\n'); err != nil || ready != "ready\n" {
			t.Fatalf("workload readiness %q, error %v", ready, err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(h.(*handle).ownership); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner := exec.Command(executable, "-test.run=^"+t.Name()+"$")
	owner.Env = append(os.Environ(), ownerFlag+"=1")
	output, err := owner.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Process.Kill(); _ = owner.Wait() }()
	var ownership Ownership
	if err := json.NewDecoder(output).Decode(&ownership); err != nil {
		t.Fatal(err)
	}
	absent := func() bool {
		return ManagedProcessAbsent(ownership.ChildPID, ownership.TreeID, ownership.ChildIdentityToken, ownership.TreeIdentityToken)
	}
	if _, stopped, err := StopOrphanedCommand(ownership, time.Second, time.Second); err != nil || stopped || absent() {
		t.Fatalf("a command whose guardian still runs was stopped: stopped=%t err=%v", stopped, err)
	}
	// A paused owner cannot stop the command when its guardian dies. Killing
	// the owner afterwards lets init reap the guardian, as after a crash.
	if err := unix.Kill(owner.Process.Pid, unix.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(ownership.GuardianPID, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = owner.Process.Kill()
	_ = owner.Wait()
	testutil.Eventually(t, 0, func() error {
		if alive, err := ProcessIdentityMatches(ownership.GuardianPID, ownership.GuardianIdentityToken); err != nil || alive {
			return fmt.Errorf("the guardian still exists: %v", err)
		}
		if !absent() {
			return fmt.Errorf("the command outlived its guardian")
		}
		return nil
	})
	result, stopped, err := StopOrphanedCommand(ownership, time.Second, time.Second)
	if err != nil || !stopped || result.Forced || result.FailureCode != FailureGuardianLost || result.EvidenceJSON == "" {
		t.Fatalf("orphaned command: %+v stopped=%t err=%v", result, stopped, err)
	}
}

func requireLinuxSandbox(t *testing.T, ctx context.Context, runner *Runner) {
	t.Helper()
	if err := runner.ProbeSandbox(ctx); err != nil {
		if os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") == "1" {
			t.Fatalf("required Bubblewrap sandbox is unavailable: %v", err)
		}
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
}

func TestLinuxSandboxRequiresSafeBubblewrap(t *testing.T) {
	for _, version := range []string{"bubblewrap 0.8.0", "bubblewrap 0.10.0", "bubblewrap 0.11.0", "invalid", "bubblewrap 0.dev"} {
		if supportedBubblewrapVersion(version) {
			t.Errorf("accepted Bubblewrap without safe mount destinations: %q", version)
		}
	}
	for _, version := range []string{"bubblewrap 0.12.0\n", "bubblewrap 0.13.1", "bubblewrap 1.0.0"} {
		if !supportedBubblewrapVersion(version) {
			t.Errorf("rejected supported Bubblewrap: %q", version)
		}
	}
}

func TestLinuxSandboxVerifiesPinnedAncestorIdentity(t *testing.T) {
	workspace := t.TempDir()
	ancestor := filepath.Join(workspace, "nested")
	if err := os.Mkdir(ancestor, 0o700); err != nil {
		t.Fatal(err)
	}
	rootFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	args, binds, files, err := linuxSandboxWorkspaceBinds(rootFile, workspace, false, []string{ancestor}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(files[1:]...)
	if !slices.Equal(args, []string{"--bind-fd", "9", workspace, "--bind-fd", "10", ancestor}) {
		t.Fatalf("unexpected Bubblewrap mount arguments %q", args)
	}
	if err := validateLinuxSandboxBinds(binds); err != nil {
		t.Fatal(err)
	}
	binds[1].Inode++
	if err := validateLinuxSandboxBinds(binds); err == nil || !strings.Contains(err.Error(), "mount identity changed") {
		t.Fatalf("expected mismatched mount to prevent releasing namespace init: %v", err)
	}
}

func TestLinuxSandboxRejectsMissingConfiguredPathWithoutCreatingPlaceholder(t *testing.T) {
	workspace := t.TempDir()
	rootFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	state := filepath.Join(workspace, "state.db-wal")
	projectOnly := filepath.Join(workspace, "opencode.json")
	spec := &SandboxSpec{ProtectedPaths: []string{projectOnly}, ConfiguredProtectedPaths: []string{state}}
	if _, err := linuxWorkspaceMasks(rootFile, workspace, workspace, spec); err == nil || !strings.Contains(err.Error(), "missing inside the writable workspace") {
		t.Fatalf("expected missing configured state to block admission: %v", err)
	}
	spec.ConfiguredProtectedPaths = nil
	layout, err := linuxWorkspaceMasks(rootFile, workspace, workspace, spec)
	args, pins := layout.masks, layout.pins
	if err != nil || len(args) != 0 || len(pins) != 0 {
		t.Fatalf("missing project-only names should leave the workspace unmodified: %q %q %v", args, pins, err)
	}
	for _, name := range []string{state, projectOnly} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("mask construction changed host workspace path %q: %v", name, err)
		}
	}
}

func TestLinuxSandboxSocketFilter(t *testing.T) {
	arch := uint32(unix.AUDIT_ARCH_X86_64)
	if runtime.GOARCH == "arm64" {
		arch = unix.AUDIT_ARCH_AARCH64
	} else if runtime.GOARCH != "amd64" {
		t.Skip("sandbox requires amd64 or arm64")
	}
	program, err := linuxSandboxFilterProgram()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		syscall, family, kind uint32
		allowed               bool
	}{
		{unix.SYS_GETPID, 0, 0, true},
		{unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_DGRAM, true},
		{unix.SYS_SOCKET, unix.AF_INET6, unix.SOCK_STREAM, true},
		{unix.SYS_SOCKET, unix.AF_UNIX, unix.SOCK_STREAM, false},
		{unix.SYS_SOCKETPAIR, unix.AF_UNIX, unix.SOCK_DGRAM | unix.SOCK_CLOEXEC, false},
		{unix.SYS_SOCKETPAIR, unix.AF_UNIX, unix.SOCK_STREAM | unix.SOCK_NONBLOCK, true},
		{unix.SYS_SOCKETPAIR, unix.AF_UNIX, unix.SOCK_SEQPACKET, true},
		{unix.SYS_SOCKETPAIR, unix.AF_INET, unix.SOCK_STREAM, false},
	} {
		words := map[uint32]uint32{0: scenario.syscall, 4: arch, 16: scenario.family, 24: scenario.kind}
		result := evaluateLinuxSandboxFilter(t, program, words)
		if (result == unix.SECCOMP_RET_ALLOW) != scenario.allowed {
			t.Errorf("socket filter decision %#x for syscall %d family %d type %d, expected allow=%v", result, scenario.syscall, scenario.family, scenario.kind, scenario.allowed)
		}
	}
}

func evaluateLinuxSandboxFilter(t *testing.T, program []unix.SockFilter, words map[uint32]uint32) uint32 {
	t.Helper()
	var register uint32
	for pc := 0; pc < len(program); pc++ {
		instruction := program[pc]
		switch instruction.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			register = words[instruction.K]
		case unix.BPF_ALU | unix.BPF_AND | unix.BPF_K:
			register &= instruction.K
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			if register == instruction.K {
				pc += int(instruction.Jt)
			} else {
				pc += int(instruction.Jf)
			}
		case unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			if register&instruction.K != 0 {
				pc += int(instruction.Jt)
			} else {
				pc += int(instruction.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return instruction.K
		default:
			t.Fatalf("unhandled filter instruction %#x", instruction.Code)
		}
	}
	t.Fatal("socket filter ended without a decision")
	return 0
}

func TestLinuxCommandsShareTheRunHomeButNotTheirTemporaryFolder(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, t.Context(), runner)
	requireRunHomeSharedAndTempPrivate(t, runner, t.TempDir())
}

func TestLinuxJVMReachesItsBrokerThroughTheAgent(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, t.Context(), runner)
	broker, err := commandsandbox.NewBroker(t.Context(), commandsandbox.Options{Policy: netaccess.Policy{Level: netaccess.Limited}, SocketDir: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	requireJVMReachesBroker(t, runner, t.TempDir(), func(spec *SandboxSpec) {
		spec.ProxyURL, spec.ProxySocket = broker.ProxyURL, broker.SocketPath
	})
}

func TestLinuxRunsAProgramItsToolchainVariableNames(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, t.Context(), runner)
	requireToolchainVariable(t, runner, t.TempDir())
}

// Linux relays exactly 127.0.0.1:P into the namespace, so a port hold would
// be a descriptor no launcher uses.
func TestLinuxSandboxRefusesLoopbackPortHold(t *testing.T) {
	hold, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	err = attachGuardianReservation(&exec.Cmd{}, &SandboxSpec{LoopbackPorts: []LoopbackPort{{Port: 41001, Hold: hold}}})
	if err == nil || !strings.Contains(err.Error(), "hold") {
		t.Fatalf("expected a refusal of the port hold, got %v", err)
	}
}

// A read-only workspace is bound read-only, and each existing folder with a
// writable name read-write, outermost only and after its parents.
func TestLinuxSandboxBindsAReadOnlyWorkspaceWithWritableFolders(t *testing.T) {
	workspace := t.TempDir()
	for _, folder := range []string{"node_modules/pkg/node_modules", "web/node_modules", "web/src", ".git"} {
		if err := os.MkdirAll(filepath.Join(workspace, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rootFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	spec := &SandboxSpec{ReadOnlyWorkspace: true, WritableNames: []string{"node_modules", ".next"}, ReservedNames: []string{".git"}}
	layout, err := linuxWorkspaceMasks(rootFile, workspace, workspace, spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(workspace, "node_modules"), filepath.Join(workspace, "web/node_modules")}; !slices.Equal(layout.writable, want) {
		t.Fatalf("writable folders %q, want %q", layout.writable, want)
	}
	args, _, files, err := linuxSandboxWorkspaceBinds(rootFile, workspace, true, layout.pins, layout.writable)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(files[1:]...)
	want := []string{"--ro-bind-fd", "9", workspace, "--bind-fd", "10", filepath.Join(workspace, "node_modules"), "--bind-fd", "11", filepath.Join(workspace, "web/node_modules")}
	if !slices.Equal(args, want) {
		t.Fatalf("Bubblewrap mount arguments %q, want %q", args, want)
	}
	if !slices.Contains(layout.masks, filepath.Join(workspace, ".git")) {
		t.Fatalf("reserved .git is not masked: %q", layout.masks)
	}
}

func TestLinuxRunsAVersionManagerShim(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, t.Context(), runner)
	requireVersionManagerShim(t, runner, t.TempDir())
}

func TestLinuxRunsAProgramLinkedIntoTheRunHome(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxSandbox(t, t.Context(), runner)
	requireRunHomeLinkToToolchain(t, runner, t.TempDir())
}
