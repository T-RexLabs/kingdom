package processguardian

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSeatbeltExecDescriptorAllowlist(t *testing.T) {
	const childFlag = "KINGDOM_TEST_SEATBELT_DESCRIPTOR_CHILD"
	const readinessFD, inheritedFD = 4, 64
	if os.Getenv(childFlag) == "1" {
		flags, err := unix.FcntlInt(inheritedFD, unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			t.Fatalf("fixture did not inherit its test descriptor: flags %d, error %v", flags, err)
		}
		var limit unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
			t.Fatal(err)
		}
		limit.Cur = 32
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
			t.Fatal(err)
		}
		if _, err := unix.FcntlInt(readinessFD, unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		if err := prepareSeatbeltExecDescriptors(readinessFD); err != nil {
			t.Fatal(err)
		}
		flags, err = unix.FcntlInt(inheritedFD, unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Fatalf("inherited descriptor was not marked close-on-exec: flags %d, error %v", flags, err)
		}
		flags, err = unix.FcntlInt(readinessFD, unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			t.Fatalf("trusted readiness descriptor was not preserved: flags %d, error %v", flags, err)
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
	command.ExtraFiles[readinessFD-3] = fixture
	command.ExtraFiles[inheritedFD-3] = fixture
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
		`(allow file-read-data (literal "/"))`, "(deny file-link)", `(remote tcp4 "127.0.0.1:42371")`,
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
			Workspace: workspace, ScratchDir: scratch, ProtectedPaths: []string{private},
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
	for _, directory := range []string{workspace, toolchain, sibling, protected} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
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
					Workspace: workspace, ScratchDir: t.TempDir(),
					ToolchainRoots: []string{toolchain}, ProtectedPaths: []string{protected},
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
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is not installed")
	}
	toolchain, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(node)))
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
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), ToolchainRoots: []string{toolchain}},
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
			Workspace: workspace, ScratchDir: t.TempDir(),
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
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir()},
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

func TestSeatbeltBrokerReservationPinsListener(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().(*net.TCPAddr)
	reservation, err := listener.File()
	if err != nil {
		t.Fatal(err)
	}
	defer reservation.Close()
	command := &exec.Cmd{ExtraFiles: make([]*os.File, guardianBrokerReservationFD-3)}
	sandbox := &SandboxSpec{ProxyURL: "http://probe:probe@" + address.String(), BrokerReservation: reservation}
	if err := attachGuardianReservation(command, sandbox); err != nil {
		t.Fatal(err)
	}
	if command.ExtraFiles[guardianBrokerReservationFD-3] != reservation {
		t.Fatal("reservation is missing from guardian descriptor list")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if competing, err := net.ListenTCP("tcp4", address); err == nil {
		_ = competing.Close()
		t.Fatal("broker port became available while its reservation was open")
	}
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	competing, err := net.ListenTCP("tcp4", address)
	if err != nil {
		t.Fatalf("broker port remained unavailable after release: %v", err)
	}
	defer competing.Close()
}

func TestSeatbeltBrokerReservationRefusesBoundNonlistener(t *testing.T) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err != nil {
		t.Fatal(err)
	}
	unix.CloseOnExec(fd)
	reservation := os.NewFile(uintptr(fd), "bound-nonlistener")
	defer reservation.Close()
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	address, err := unix.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	proxy := "http://probe:probe@127.0.0.1:" + strconv.Itoa(address.(*unix.SockaddrInet4).Port)
	if err := validateSeatbeltReservation(reservation, proxy); err == nil || !strings.Contains(err.Error(), "not a listening socket") {
		t.Fatalf("expected the bound nonlistener to be rejected, got %v", err)
	}
}

func TestSeatbeltProxyLaunchRequiresNativeExactAddressProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	probeErr := probeSeatbelt(ctx, runner.executable, true)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	reservation, err := listener.File()
	if err != nil {
		t.Fatal(err)
	}
	defer reservation.Close()
	workspace := seatbeltTestDirectory(t)
	command := Command{
		Path: "/bin/sh", Args: []string{"-c", "printf run > marker"}, Dir: workspace,
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(),
			ProxyURL: "http://probe:probe@" + listener.Addr().String(), BrokerReservation: reservation,
		},
	}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
	marker := filepath.Join(workspace, "marker")
	if probeErr != nil {
		var launch *LaunchError
		if !errors.As(err, &launch) || !launch.OwnershipPersisted || !launch.Result.Quiescent || launch.Result.FailureCode != "sandbox_setup_failed" {
			t.Fatalf("exact endpoint probe failed (%v), expected sandbox setup failure, got %#v", probeErr, err)
		}
		if !strings.Contains(launch.Result.FailureText, "exact loopback HTTPS broker is unavailable") {
			t.Fatalf("missing exact-broker diagnostic: %s", launch.Result.FailureText)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("shell ran without exact broker enforcement: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	result, err := handle.Wait(ctx)
	if err != nil || !result.Quiescent || result.ExitCode != 0 {
		t.Fatalf("approved proxy command result %+v, wait error %v", result, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}

func seatbeltTestDirectory(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}
