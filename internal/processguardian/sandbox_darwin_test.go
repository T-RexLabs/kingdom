package processguardian

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/netaccess"
)

func TestSeatbeltExecDescriptorAllowlist(t *testing.T) {
	const childFlag = "KINGDOM_TEST_SEATBELT_DESCRIPTOR_CHILD"
	const extraFiles, readinessFD, inheritedFD = 2, commandExecStatusFD, 64
	// The command's extra files and the readiness pipe survive exec. The
	// descriptor right after the extra files and any other inherited one do not.
	kept := []int{3, 4, readinessFD}
	closed := []int{3 + extraFiles, inheritedFD}
	if os.Getenv(childFlag) == "1" {
		for _, fd := range slices.Concat(kept, closed) {
			flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			if err != nil || flags&unix.FD_CLOEXEC != 0 {
				t.Fatalf("fixture did not inherit test descriptor %d: flags %d, error %v", fd, flags, err)
			}
		}
		var limit unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
			t.Fatal(err)
		}
		limit.Cur = 32
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
			t.Fatal(err)
		}
		for _, fd := range kept {
			if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
				t.Fatal(err)
			}
		}
		if err := prepareSeatbeltExecDescriptors(readinessFD, extraFiles); err != nil {
			t.Fatal(err)
		}
		for _, fd := range closed {
			flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			if err != nil || flags&unix.FD_CLOEXEC == 0 {
				t.Fatalf("descriptor %d was not marked close-on-exec: flags %d, error %v", fd, flags, err)
			}
		}
		for _, fd := range kept {
			flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			if err != nil || flags&unix.FD_CLOEXEC != 0 {
				t.Fatalf("descriptor %d was not preserved: flags %d, error %v", fd, flags, err)
			}
		}
		return
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	command := exec.CommandContext(t.Context(), executable, "-test.run=^TestSeatbeltExecDescriptorAllowlist$")
	command.Env = append(os.Environ(), childFlag+"=1")
	command.ExtraFiles = make([]*os.File, inheritedFD-2)
	for _, fd := range slices.Concat(kept, closed) {
		command.ExtraFiles[fd-3] = fixture
	}
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("descriptor allowlist check: %v\n%s", err, output)
	}
}

func TestSeatbeltArgumentsParameterizePaths(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), `work" ) (allow default)`)
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	workspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(workspace, ".git")
	spec := SandboxSpec{
		Workspace:      workspace,
		ScratchDir:     t.TempDir(),
		HomeDir:        t.TempDir(),
		ProtectedPaths: []string{protected},
		ProxyURL:       "http://user:command-secret@127.0.0.1:42371",
	}
	args, err := seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec, "launch", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	profile := args[2]
	if strings.Contains(profile, workspace) || strings.Contains(strings.Join(args, " "), "command-secret") {
		t.Fatal("host path or broker credential appeared in the profile or arguments")
	}
	for _, path := range []string{workspace, protected} {
		if !slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "PATH_") && strings.HasSuffix(arg, "="+path) }) {
			t.Fatalf("path parameter for %q is missing", path)
		}
	}
	for _, rule := range []string{
		"(deny default)", "(syscall-number SYS_ptrace)", `(deny process-exec (literal "/sbin/launchd"))`,
		`(allow file-read-data (literal "/"))`, "(deny file-link)", `(remote tcp4 "localhost:42371")`,
		`(allow mach-lookup (global-name "com.apple.trustd.agent"))`,
	} {
		if !strings.Contains(profile, rule) {
			t.Fatalf("missing profile restriction %q", rule)
		}
	}
	if strings.Index(profile, "allow file-read* file-write*") > strings.Index(profile, "deny file-read* file-write*") {
		t.Fatal("protected path deny must follow workspace allow")
	}
	if strings.Contains(profile, `(subpath "/")`) {
		t.Fatal("the root directory grant must cover only the directory itself")
	}
	for _, invalid := range []string{"http://localhost:123", "http://127.0.0.1:0", "http://127.0.0.1:123/path"} {
		spec.ProxyURL = invalid
		if _, err := seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec); err == nil {
			t.Errorf("accepted invalid broker endpoint %q", invalid)
		}
	}
}

func TestSeatbeltNativeLaunch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(ctx); err != nil {
		t.Fatal(err)
	}
	workspace, scratch := seatbeltTestDirectory(t), t.TempDir()
	private := filepath.Join(workspace, ".git")
	if err := os.WriteFile(private, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(workspace, "alias")
	if err := os.Symlink(private, alias); err != nil {
		t.Fatal(err)
	}
	command := Command{
		Path: "/bin/sh",
		Args: []string{"-c", `printf run > marker
/bin/test -d "$HOME" || exit 2
/bin/cat "$1" >/dev/null 2>&1 && exit 3
/bin/ln marker marker-link >/dev/null 2>&1 && exit 4
/bin/cp marker marker-copy`, "seatbelt", alias},
		Dir: workspace,
		Env: []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ProtectedPaths: []string{private},
		},
	}
	marker := filepath.Join(workspace, "marker")
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Errorf("shell ran before persistence: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	stderr, err := io.ReadAll(handle.Stderr())
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(ctx)
	if err != nil || result.ExitCode != 0 || !result.Quiescent || result.Forced || result.EvidenceSHA256 == "" {
		t.Fatalf("unexpected sandbox result %+v, stderr %s, wait error %v", result, stderr, err)
	}
	if content, err := os.ReadFile(marker); err != nil || string(content) != "run" {
		t.Fatalf("workspace write = %q with error %v", content, err)
	}
	if _, err := os.Lstat(filepath.Join(workspace, "marker-link")); !os.IsNotExist(err) {
		t.Fatalf("workspace hardlink should be denied: %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(workspace, "marker-copy")); err != nil || string(content) != "run" {
		t.Fatalf("workspace copy = %q with error %v", content, err)
	}
}

func TestSeatbeltRunsSystemTools(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	root := seatbeltTestDirectory(t)
	workspace := filepath.Join(root, "projects", "workspace")
	toolchain := filepath.Join(root, "tools", "toolchain")
	sibling := filepath.Join(root, "projects", "sibling")
	protected := filepath.Join(workspace, ".git")
	toolchainBin := filepath.Join(toolchain, "bin")
	beside := filepath.Join(root, "tools", "credentials.toml")
	hidden := filepath.Join(toolchain, "var")
	for _, directory := range []string{workspace, toolchainBin, hidden, sibling, protected} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(toolchainBin, "kd-hello"), []byte("#!/bin/sh\necho hello\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{beside, filepath.Join(hidden, "data")} {
		if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workspace, "main.c"), []byte("#include <stdio.h>\nint main(void) { return puts(\"built\") < 0; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "Makefile"), []byte("all:\n\tcc main.c -o main && ./main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "translated.c"), []byte(`#include <stdio.h>
#include <sys/sysctl.h>
int main(void) {
	int translated = 0;
	size_t size = sizeof translated;
	if (sysctlbyname("sysctl.proc_translated", &translated, &size, NULL, 0) != 0) return 1;
	return puts(translated ? "translated" : "native") < 0;
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	nativeArch, intelRuns := "-x86_64", "native"
	if appleSilicon, err := unix.SysctlUint32("hw.optional.arm64"); err == nil && appleSilicon == 1 {
		nativeArch, intelRuns = "-arm64", "translated"
	}
	var noIntel string
	if exec.Command("/usr/bin/arch", "-x86_64", "/usr/bin/true").Run() != nil {
		noIntel = "Rosetta is not installed"
	}
	for _, test := range []struct {
		name, script, skip string
		exit               int
	}{
		{name: "shell starts without diagnostics", script: "/bin/sh -c :"},
		{name: "kernel version is readable", script: "/usr/bin/uname -v >/dev/null"},
		{name: "programs start other programs", script: "echo text | /usr/bin/xargs /bin/echo >/dev/null"},
		{name: "make and the C compiler work", script: "/usr/bin/make -s >/dev/null"},
		{name: "git starts", script: "/usr/bin/git --version >/dev/null"},
		{name: "system programs resolve", script: "/bin/realpath /usr/bin/uname /System/Library >/dev/null && /usr/bin/arch " + nativeArch + " /usr/bin/true"},
		{name: "Intel programs run and report whether they are translated", skip: noIntel, script: `cc -arch x86_64 translated.c -o translated &&
test "$(./translated)" = ` + intelRuns + ` && test "$(/usr/bin/arch -x86_64 ./translated)" = ` + intelRuns},
		{name: "Python runs child processes and pools", script: `/usr/bin/python3 -c 'import multiprocessing, subprocess
subprocess.check_call(["/usr/bin/true"])
multiprocessing.get_context("fork").Pool(2).map(abs, [1, 2])'`},
		{name: "localhost resolves", script: `/usr/bin/python3 -c 'import socket; socket.getaddrinfo("localhost", 80)'`},
		{name: "standard streams open by path", script: `/bin/bash -c '/bin/cat <(echo text) >/dev/null' && echo text | /usr/bin/tee /dev/stdout >/dev/null && echo text | /bin/cat /dev/stdin >/dev/null`},
		{name: "shared system data is readable", script: "/usr/bin/file main.c >/dev/null && /usr/bin/perl -e 1"},
		{name: "time zones work", script: `test "$(TZ=Asia/Tokyo /bin/date -r 0 +%H)" = 09`},
		{name: "curl starts and stays offline", script: "/usr/bin/curl -s --max-time 5 https://kingdom.invalid", exit: 6},
		{name: "programs on the given PATH run by name", script: `test "$(kd-hello)" = hello`},
		{name: "the given PATH comes before the system folders", script: `test "$PATH" = ` + strconv.Quote(toolchainBin+":/usr/bin:/bin:/usr/sbin:/sbin")},
		{name: "files beside a granted folder stay hidden", script: "/bin/cat " + strconv.Quote(beside) + " 2>/dev/null", exit: 1},
		{name: "hidden folders inside a granted folder stay hidden", script: "/bin/cat " + strconv.Quote(filepath.Join(hidden, "data")) + " 2>/dev/null", exit: 1},
		{name: "workspace parents resolve", script: "/usr/bin/stat " + strconv.Quote(filepath.Dir(workspace)) + " / >/dev/null"},
		{name: "toolchain parents resolve", script: "/usr/bin/stat " + strconv.Quote(filepath.Dir(toolchain)) + " >/dev/null"},
		{name: "the usr folder cannot be listed", script: "/bin/ls /usr 2>/dev/null", exit: 1},
		{name: "the System folder cannot be listed", script: "/bin/ls /System 2>/dev/null", exit: 1},
		{name: "Rosetta's folder cannot be listed", script: "/bin/ls /Library/Apple/usr/libexec/oah 2>/dev/null", exit: 1},
		{name: "Rosetta's translation cache stays hidden", script: "/usr/bin/stat /private/var/db/oah 2>/dev/null", exit: 1},
		{name: "parents cannot be listed", script: "/bin/ls " + strconv.Quote(filepath.Dir(workspace)) + " 2>/dev/null", exit: 1},
		{name: "siblings stay hidden", script: "/usr/bin/stat " + strconv.Quote(sibling) + " 2>/dev/null", exit: 1},
		{name: "protected paths stay hidden", script: "/usr/bin/stat .git 2>/dev/null", exit: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.skip != "" {
				t.Skip(test.skip)
			}
			handle, err := runner.Start(t.Context(), Command{
				Path: "/bin/sh", Args: []string{"-c", test.script}, Dir: workspace,
				Sandbox: &SandboxSpec{
					Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(),
					ToolchainRoots: []string{toolchain}, Path: []string{toolchainBin}, HiddenPaths: []string{hidden}, ProtectedPaths: []string{protected},
				},
			}, func(context.Context, Ownership) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			_ = handle.Stdin().Close()
			stderr, err := io.ReadAll(handle.Stderr())
			if err != nil {
				t.Fatal(err)
			}
			result := waitSeatbeltCommand(t, handle)
			if result.ExitCode != test.exit || !result.Quiescent || len(stderr) != 0 {
				t.Fatalf("exit %d, want %d, quiescent %t, stderr %q", result.ExitCode, test.exit, result.Quiescent, stderr)
			}
		})
	}
}

func TestSeatbeltRunsNPMScripts(t *testing.T) {
	// Some Node installs, such as the runtime pnpm downloads, have no npm, so
	// the toolchain is the one npm belongs to.
	npm, err := exec.LookPath("npm")
	if err != nil {
		t.Skip("npm is not installed")
	}
	bin := filepath.Dir(npm)
	if _, err := os.Stat(filepath.Join(bin, "node")); err != nil {
		t.Skipf("npm in %s has no node beside it", bin)
	}
	toolchain, err := filepath.EvalSymlinks(filepath.Dir(bin))
	if err != nil {
		t.Fatal(err)
	}
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	workspace := seatbeltTestDirectory(t)
	if err := os.WriteFile(filepath.Join(workspace, "package.json"), []byte(`{"scripts":{"greet":"echo from-npm"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	handle, err := runner.Start(t.Context(), Command{
		Path: "/bin/sh", Args: []string{"-c", "npm run --silent greet 2>&1"}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), ToolchainRoots: []string{toolchain}, Path: []string{filepath.Join(toolchain, "bin")}},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if result := waitSeatbeltCommand(t, handle); result.ExitCode != 0 || result.Forced || string(output) != "from-npm\n" {
		t.Fatalf("result %+v, output %q", result, output)
	}
}

func TestSeatbeltCancellationQuiescesChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	workspace := seatbeltTestDirectory(t)
	command := Command{
		Path: "/bin/sh",
		Args: []string{"-c", `sleep 60 & printf '%d\n' "$!" > child-ready; wait`},
		Dir:  workspace,
		Env:  []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(),
		},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = handle.Cancel(cleanup)
	})
	_ = handle.Stdin().Close()
	var child int
	for child <= 0 {
		if raw, err := os.ReadFile(filepath.Join(workspace, "child-ready")); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		select {
		case <-ctx.Done():
			t.Fatal("child did not start")
		case <-time.After(time.Millisecond * 10):
		}
	}
	if err := handle.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(ctx)
	if err != nil || !result.Quiescent || !result.Forced || result.EvidenceSHA256 == "" {
		t.Fatalf("cancellation result %+v, wait error %v", result, err)
	}
	if err := syscall.Kill(child, 0); err != syscall.ESRCH {
		t.Fatalf("sandbox descendant %d still exists: %v", child, err)
	}
}

func TestSeatbeltRejectsReplacedWorkingDirectory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	workspace := seatbeltTestDirectory(t)
	directory := filepath.Join(workspace, "cwd")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := seatbeltTestDirectory(t)
	command := Command{
		Path: "/bin/sh", Args: []string{"-c", "printf run > marker"}, Dir: directory,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()},
	}
	_, err = runner.Start(ctx, command, func(context.Context, Ownership) error {
		if err := os.Rename(directory, directory+"-old"); err != nil {
			return err
		}
		return os.Symlink(outside, directory)
	})
	var launch *LaunchError
	if !errors.As(err, &launch) || !launch.OwnershipPersisted || !launch.Result.Quiescent || launch.Result.FailureCode != "sandbox_setup_failed" {
		t.Fatalf("expected a stopped sandbox setup failure, got %#v", err)
	}
	if !strings.Contains(launch.Result.FailureText, "outside the claimed workspace") {
		t.Fatalf("missing working-directory failure detail: %s", launch.Result.FailureText)
	}
	if _, err := os.Stat(filepath.Join(outside, "marker")); !os.IsNotExist(err) {
		t.Fatalf("shell ran outside its claimed directory: %v", err)
	}
}

func testBrokerReservation(t *testing.T, ctx context.Context) (*commandsandbox.Broker, *os.File, *os.File) {
	t.Helper()
	broker, err := commandsandbox.NewBroker(ctx, commandsandbox.Options{Policy: netaccess.Policy{Level: netaccess.Limited}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	listener, portHold, err := broker.DuplicateReservation()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeFiles(listener, portHold) })
	return broker, listener, portHold
}

func TestSeatbeltBrokerReservationPinsPort(t *testing.T) {
	broker, listener, portHold := testBrokerReservation(t, t.Context())
	granted, grantedHold, err := commandsandbox.ReserveLoopbackPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(grantedHold)
	defer granted.Close()
	command := &exec.Cmd{ExtraFiles: make([]*os.File, guardianFirstReservationFD-3)}
	sandbox := &SandboxSpec{
		ProxyURL: broker.ProxyURL, BrokerReservation: listener, BrokerPortHold: portHold,
		LoopbackPorts: []LoopbackPort{{Port: granted.Addr().(*net.TCPAddr).Port, Hold: grantedHold}},
	}
	if err := attachGuardianReservation(command, sandbox); err != nil {
		t.Fatal(err)
	}
	if want := []*os.File{listener, portHold, grantedHold}; !slices.Equal(command.ExtraFiles[guardianFirstReservationFD-3:], want) {
		t.Fatal("reservation is missing from guardian descriptor list")
	}
	if count := guardianReservationDescriptors(wireSpec{Command: Command{Sandbox: sandbox}}); count != 3 {
		t.Fatalf("guardian expects %d reservation descriptors, want 3", count)
	}
	endpoint, err := seatbeltBrokerAddress(broker.ProxyURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(endpoint.Port)
	// ":port" is the dual-stack wildcard that Node's and Go's listen(port) use.
	for _, address := range []string{"127.0.0.1:" + port, "0.0.0.0:" + port, ":" + port} {
		if competing, err := net.Listen("tcp", address); err == nil {
			_ = competing.Close()
			t.Fatalf("broker port became available on %s while its reservation was open", address)
		}
	}
	closeFiles(listener, portHold)
	competing, err := net.ListenTCP("tcp4", endpoint)
	if err != nil {
		t.Fatalf("broker port remained unavailable after release: %v", err)
	}
	defer competing.Close()
}

// The guardian's own copies keep the broker port held while the command
// runs, after the caller has dropped its copies, until it proves the command
// stopped.
func TestSeatbeltGuardianHoldsBrokerPortUntilCommandStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	broker, listener, portHold := testBrokerReservation(t, ctx)
	endpoint, err := seatbeltBrokerAddress(broker.ProxyURL)
	if err != nil {
		t.Fatal(err)
	}
	workspace := seatbeltTestDirectory(t)
	command := Command{
		Path: "/bin/cat", Dir: workspace, Env: []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(),
			ProxyURL: broker.ProxyURL, BrokerReservation: listener, BrokerPortHold: portHold,
		},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	closeFiles(listener, portHold)
	port := strconv.Itoa(endpoint.Port)
	for _, address := range []string{"127.0.0.1:" + port, "0.0.0.0:" + port, ":" + port} {
		if competing, err := net.Listen("tcp", address); err == nil {
			_ = competing.Close()
			t.Fatalf("broker port became available on %s while the command ran", address)
		}
	}
	_ = handle.Stdin().Close()
	if result, err := handle.Wait(ctx); err != nil || !result.Quiescent {
		t.Fatalf("command result %+v, wait error %v", result, err)
	}
	competing, err := net.Listen("tcp", ":"+port)
	if err != nil {
		t.Fatalf("broker port remained held after the command stopped: %v", err)
	}
	_ = competing.Close()
}

func TestSeatbeltBrokerReservationRefusesIncompleteHold(t *testing.T) {
	broker, listener, portHold := testBrokerReservation(t, t.Context())
	if err := validateSeatbeltReservation(listener, portHold, broker.ProxyURL); err != nil {
		t.Fatal(err)
	}
	socket := func(family int, address unix.Sockaddr, v6only, listen bool) (*os.File, int) {
		t.Helper()
		fd, err := unix.Socket(family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
		if err != nil {
			t.Fatal(err)
		}
		unix.CloseOnExec(fd)
		file := os.NewFile(uintptr(fd), "reservation test socket")
		t.Cleanup(func() { _ = file.Close() })
		// Like Go's listeners, so a loopback listener can share a hold's port.
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
			t.Fatal(err)
		}
		if family == unix.AF_INET6 {
			value := 0
			if v6only {
				value = 1
			}
			if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, value); err != nil {
				t.Fatal(err)
			}
		}
		if err := unix.Bind(fd, address); err != nil {
			t.Fatal(err)
		}
		if listen {
			if err := unix.Listen(fd, 1); err != nil {
				t.Fatal(err)
			}
		}
		bound, err := unix.Getsockname(fd)
		if err != nil {
			t.Fatal(err)
		}
		switch bound := bound.(type) {
		case *unix.SockaddrInet4:
			return file, bound.Port
		case *unix.SockaddrInet6:
			return file, bound.Port
		}
		t.Fatalf("unexpected socket address %#v", bound)
		return nil, 0
	}
	loopback := func(port int) unix.Sockaddr { return &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: port} }
	proxyFor := func(port int) string { return "http://probe:probe@127.0.0.1:" + strconv.Itoa(port) }

	ipv6Only, ipv6OnlyPort := socket(unix.AF_INET6, &unix.SockaddrInet6{}, true, false)
	ipv6OnlyListener, _ := socket(unix.AF_INET, loopback(ipv6OnlyPort), false, true)
	ipv4Wildcard, ipv4Port := socket(unix.AF_INET, &unix.SockaddrInet4{}, false, false)
	ipv4Listener, _ := socket(unix.AF_INET, loopback(ipv4Port), false, true)
	listeningHold, listeningPort := socket(unix.AF_INET6, &unix.SockaddrInet6{}, false, true)
	listeningHoldListener, _ := socket(unix.AF_INET, loopback(listeningPort), false, true)
	idle, idlePort := socket(unix.AF_INET6, &unix.SockaddrInet6{}, false, false)
	idleListener, _ := socket(unix.AF_INET, loopback(idlePort), false, false)
	otherHold, _ := socket(unix.AF_INET6, &unix.SockaddrInet6{}, false, false)
	for _, tc := range []struct {
		name               string
		listener, portHold *os.File
		proxy, want        string
	}{
		{"hold on another port", listener, otherHold, broker.ProxyURL, "on every address"},
		{"listener as hold", listener, listener, broker.ProxyURL, "on every address"},
		{"IPv4 wildcard hold", ipv4Listener, ipv4Wildcard, proxyFor(ipv4Port), "on every address"},
		{"IPv6-only hold", ipv6OnlyListener, ipv6Only, proxyFor(ipv6OnlyPort), "does not cover IPv4"},
		{"listening hold", listeningHoldListener, listeningHold, proxyFor(listeningPort), "accepts connections"},
		{"idle listener", idleListener, idle, proxyFor(idlePort), "not a listening socket"},
		{"listener on another endpoint", idleListener, portHold, broker.ProxyURL, "does not own the proxy endpoint"},
	} {
		if err := validateSeatbeltReservation(tc.listener, tc.portHold, tc.proxy); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

// The command reaches its own broker, which refuses hosts outside its grant,
// and no other port on this Mac's loopback or network addresses.
func TestSeatbeltProxyLaunchReachesOnlyItsBroker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := probeSeatbelt(ctx, runner.executable, true); err != nil {
		t.Fatal(err)
	}
	broker, listener, portHold := testBrokerReservation(t, ctx)
	other, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	targets := []string{other.Addr().String()}
	if local := seatbeltNonloopbackAddress(t); local != nil {
		network, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: local})
		if err != nil {
			t.Fatal(err)
		}
		defer network.Close()
		targets = append(targets, network.Addr().String())
	}
	script := `status=$(/usr/bin/curl -sS -o /dev/null -w '%{http_connect}' https://denied.example/ 2>/dev/null)
[ "$status" = 403 ] || { echo "denied host: CONNECT status $status"; exit 2; }
for target in "$@"; do
  /usr/bin/nc -z -G 1 "${target%:*}" "${target##*:}" 2>/dev/null && { echo "reached $target"; exit 3; }
done
if [ -n "$LIVE" ]; then
  /usr/bin/curl -fsS -o /dev/null https://registry.npmjs.org/vite || exit 4
fi
printf ok > marker`
	workspace := seatbeltTestDirectory(t)
	env := []string{"PATH=/usr/bin:/bin"}
	if os.Getenv("KINGDOM_TEST_LIVE_REGISTRY") == "1" {
		env = append(env, "LIVE=1")
	}
	command := Command{
		Path: "/bin/sh", Args: append([]string{"-c", script, "probe"}, targets...), Dir: workspace, Env: env,
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(),
			ProxyURL: broker.ProxyURL, BrokerReservation: listener, BrokerPortHold: portHold,
		},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(ctx)
	if err != nil || !result.Quiescent || result.ExitCode != 0 {
		t.Fatalf("proxy command result %+v, output %q, wait error %v", result, output, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "marker")); err != nil {
		t.Fatal(err)
	}
}

// seatbeltCertificateCheck verifies the chain in its argument against the
// system roots, as Go's TLS client does, at a time when the chain was valid.
const seatbeltCertificateCheck = `package main

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"time"
)

func main() {
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	var chain []*x509.Certificate
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			panic(err)
		}
		chain = append(chain, certificate)
	}
	intermediates := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		intermediates.AddCert(certificate)
	}
	_, err = chain[0].Verify(x509.VerifyOptions{Intermediates: intermediates, CurrentTime: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
`

// Go verifies certificates through the user's trust agent. A command with
// HTTPS access may reach it; an offline command may not.
func TestSeatbeltNetworkedCommandVerifiesCertificates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	workspace := seatbeltTestDirectory(t)
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte(seatbeltCertificateCheck), 0o600); err != nil {
		t.Fatal(err)
	}
	checker := filepath.Join(workspace, "check-certificate")
	build := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", checker, source)
	build.Env = append(os.Environ(), "CGO_ENABLED=1")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build certificate check: %v\n%s", err, output)
	}
	chain, err := os.ReadFile(filepath.Join("testdata", "proxy-golang-org-chain.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "chain.pem"), chain, 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(networked bool) (Result, string) {
		t.Helper()
		sandbox := &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()}
		if networked {
			broker, listener, portHold := testBrokerReservation(t, ctx)
			sandbox.ProxyURL, sandbox.BrokerReservation, sandbox.BrokerPortHold = broker.ProxyURL, listener, portHold
		}
		command := Command{Path: checker, Args: []string{"chain.pem"}, Dir: workspace, Env: []string{"PATH=/usr/bin:/bin"}, Sandbox: sandbox}
		handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		_ = handle.Stdin().Close()
		output, err := io.ReadAll(handle.Stdout())
		if err != nil {
			t.Fatal(err)
		}
		result, err := handle.Wait(ctx)
		if err != nil || !result.Quiescent {
			t.Fatalf("certificate check result %+v, wait error %v", result, err)
		}
		return result, string(output)
	}
	if result, output := check(true); result.ExitCode != 0 {
		t.Fatalf("networked command could not verify a certificate: exit %d, %s", result.ExitCode, output)
	}
	if result, _ := check(false); result.ExitCode == 0 {
		t.Fatal("offline command verified a certificate, so it reached the trust agent")
	}
}

func seatbeltNonloopbackAddress(t *testing.T) net.IP {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() {
			return network.IP.To4()
		}
	}
	return nil
}

func seatbeltTestDirectory(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestSeatbeltCommandsShareTheRunHomeButNotTheirTemporaryFolder(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireRunHomeSharedAndTempPrivate(t, runner, seatbeltTestDirectory(t))
}

func TestSeatbeltJVMReachesItsBrokerThroughTheAgent(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	broker, listener, portHold := testBrokerReservation(t, t.Context())
	requireJVMReachesBroker(t, runner, seatbeltTestDirectory(t), func(spec *SandboxSpec) {
		spec.ProxyURL, spec.BrokerReservation, spec.BrokerPortHold = broker.ProxyURL, listener, portHold
	})
}

func TestSeatbeltRunsAProgramItsToolchainVariableNames(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireToolchainVariable(t, runner, seatbeltTestDirectory(t))
}

// An allowed app's port is granted on both loopback addresses, since a dev
// server may listen on ::1 alone, and carries no hold: the app owns it.
func TestSeatbeltHostPortRules(t *testing.T) {
	workspace := seatbeltTestDirectory(t)
	spec := SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), HostPorts: []int{3000, 5432}}
	args, err := seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec, "launch", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	profile := args[2]
	for _, rule := range []string{`(allow network-outbound (remote tcp "localhost:3000"))`, `(allow network-outbound (remote tcp "localhost:5432"))`, `(socket-domain AF_INET6)`} {
		if !strings.Contains(profile, rule) {
			t.Fatalf("missing rule %q in profile:\n%s", rule, profile)
		}
	}
	if strings.Contains(profile, "*:") || strings.Contains(profile, "network-inbound") {
		t.Fatalf("host ports granted more than outbound loopback:\n%s", profile)
	}
}

// Loopback ports share the broker's Seatbelt rule: one socket grant, one
// "localhost:P" rule per port, and the trust agent only for HTTPS access.
func TestSeatbeltLoopbackPortRules(t *testing.T) {
	workspace := seatbeltTestDirectory(t)
	spec := SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), LoopbackPorts: []LoopbackPort{{Port: 41001}, {Port: 41002}}}
	args, err := seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec, "launch", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	profile := args[2]
	for _, rule := range []string{`(remote tcp4 "localhost:41001")`, `(remote tcp4 "localhost:41002")`} {
		if !strings.Contains(profile, rule) {
			t.Fatalf("missing port rule %q", rule)
		}
	}
	if strings.Count(profile, "(allow system-socket") != 1 || strings.Contains(profile, "trustd") || strings.Contains(profile, "*:") {
		t.Fatalf("unexpected network rules in profile:\n%s", profile)
	}
	spec.ProxyURL = "http://user:secret@127.0.0.1:42371"
	args, err = seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec, "launch", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	if profile := args[2]; strings.Count(profile, "(allow system-socket") != 1 || strings.Count(profile, `(remote tcp4 "localhost:`) != 3 {
		t.Fatalf("broker and ports must share one socket grant:\n%s", profile)
	}
}

// Chromium registers a rendezvous service named after its own process, the
// gate's, which it keeps through the exec chain. The profile allows exactly
// that name, so the browser never reaches another Chromium's service.
func TestSeatbeltChromiumRendezvousRule(t *testing.T) {
	spec := SandboxSpec{Workspace: seatbeltTestDirectory(t), ScratchDir: t.TempDir(), HomeDir: t.TempDir()}
	args, err := seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec, "launch", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(args[2], "MachPortRendezvousServer") {
		t.Fatalf("a command that is not Chromium may use the rendezvous service:\n%s", args[2])
	}
	spec.Chromium = true
	args, err = seatbeltArguments("/usr/local/bin/kd", "kingdom.command.test", spec, "launch", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	rule := fmt.Sprintf(`(allow mach-register mach-lookup (global-name "org.chromium.Chromium.MachPortRendezvousServer.%d"))`, os.Getpid())
	if !strings.Contains(args[2], rule) || strings.Contains(args[2], "global-name-prefix") {
		t.Fatalf("profile lacks exactly %s:\n%s", rule, args[2])
	}
}

func TestSeatbeltGuardianHoldsLoopbackPortUntilCommandStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	listener, hold, err := commandsandbox.ReserveLoopbackPort(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	workspace := seatbeltTestDirectory(t)
	command := Command{
		Path: "/bin/cat", Dir: workspace, Env: []string{"PATH=/usr/bin:/bin"},
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), LoopbackPorts: []LoopbackPort{{Port: port, Hold: hold}}},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// The port's owner stops while the command still runs.
	_ = listener.Close()
	_ = hold.Close()
	for _, address := range []string{"0.0.0.0:" + strconv.Itoa(port), ":" + strconv.Itoa(port)} {
		if competing, err := net.Listen("tcp", address); err == nil {
			_ = competing.Close()
			t.Fatalf("granted port became available on %s while the command ran", address)
		}
	}
	_ = handle.Stdin().Close()
	if result, err := handle.Wait(ctx); err != nil || !result.Quiescent {
		t.Fatalf("command result %+v, wait error %v", result, err)
	}
	competing, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		t.Fatalf("granted port remained held after the command stopped: %v", err)
	}
	_ = competing.Close()
}

func TestSeatbeltLoopbackPortRequiresItsHold(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	listener, hold, err := commandsandbox.ReserveLoopbackPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(hold)
	defer listener.Close()
	other, otherHold, err := commandsandbox.ReserveLoopbackPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(otherHold)
	defer other.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	workspace := seatbeltTestDirectory(t)
	for _, tc := range []struct {
		name string
		hold *os.File
		want string
	}{
		{"missing hold", nil, "missing"},
		{"another port's hold", otherHold, "on every address"},
	} {
		persisted := false
		_, err := runner.Start(t.Context(), Command{
			Path: "/bin/sh", Dir: workspace,
			Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), LoopbackPorts: []LoopbackPort{{Port: port, Hold: tc.hold}}},
		}, func(context.Context, Ownership) error { persisted = true; return nil })
		if err == nil || !strings.Contains(err.Error(), tc.want) || persisted {
			t.Errorf("%s: got %v (ownership persisted %v), want a refusal naming %q", tc.name, err, persisted, tc.want)
		}
	}
}

func TestSeatbeltRunsAVersionManagerShim(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireVersionManagerShim(t, runner, seatbeltTestDirectory(t))
}

func TestSeatbeltRunsAProgramLinkedIntoTheRunHome(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	requireRunHomeLinkToToolchain(t, runner, seatbeltTestDirectory(t))
}
