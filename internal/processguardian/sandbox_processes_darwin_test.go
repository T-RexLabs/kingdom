package processguardian

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"kingdom/internal/testutil"
)

func startSeatbeltCommand(t *testing.T, script string, args ...string) Handle {
	t.Helper()
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	workspace := seatbeltTestDirectory(t)
	handle, err := runner.Start(t.Context(), Command{
		Path: "/bin/sh", Args: append([]string{"-c", script, "seatbelt"}, args...), Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir()},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = handle.Cancel(context.Background())
		_, _ = handle.Wait(context.Background())
	})
	_ = handle.Stdin().Close()
	return handle
}

func waitSeatbeltCommand(t *testing.T, handle Handle) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testutil.HangTimeout)
	defer cancel()
	result, err := handle.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func readSeatbeltPID(t *testing.T, output io.Reader) int {
	t.Helper()
	var line []byte
	for buffer := make([]byte, 1); len(line) == 0 || line[len(line)-1] != '\n'; line = append(line, buffer[0]) {
		if _, err := io.ReadFull(output, buffer); err != nil {
			t.Fatalf("read process ID after %q: %v", line, err)
		}
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(line)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func requireNoSeatbeltMembers(t *testing.T, guardID string) {
	t.Helper()
	query, err := newSeatbeltProcessQuery(seatbeltCommandName(guardID))
	if err != nil {
		t.Fatal(err)
	}
	// A survivor that keeps forking is caught by one of many scans.
	for range 100 {
		if scan, err := query.scan(0); err != nil || len(scan.members) > 0 {
			t.Fatalf("processes %v survived the command, error %v", scan.members, err)
		}
	}
}

func TestSeatbeltStopsDetachedProcesses(t *testing.T) {
	// Perl's fork keeps its parent's sandbox but nothing else Kingdom could
	// follow: it starts a session of its own, with an empty environment.
	handle := startSeatbeltCommand(t, `exec /usr/bin/perl -MPOSIX -e '
		$| = 1;
		if (my $child = fork) { print "$child\n"; exit 0 }
		POSIX::setsid(); %ENV = (); close STDOUT; close STDERR; $SIG{TERM} = "IGNORE"; sleep 60 while 1'`)
	detached := readSeatbeltPID(t, handle.Stdout())
	result := waitSeatbeltCommand(t, handle)
	if !result.Quiescent || result.FailureCode != FailureDescendantLeak {
		t.Fatalf("detached process was not reported and stopped: %+v", result)
	}
	if err := syscall.Kill(detached, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("detached process %d still exists: %v", detached, err)
	}
}

func TestSeatbeltStopsProcessesThatKeepForking(t *testing.T) {
	// Each chain replaces itself with a detached child as fast as it can.
	handle := startSeatbeltCommand(t, `exec /usr/bin/perl -MPOSIX -e '
		$| = 1; $SIG{$_} = "IGNORE" for qw(TERM INT HUP);
		my $end = time + 120;
		for (1 .. 8) { next if fork; while (time < $end) { POSIX::setsid(); my $child = fork; POSIX::_exit(0) if $child; } POSIX::_exit(0) }
		print "$$\n"; sleep 120'`)
	readSeatbeltPID(t, handle.Stdout())
	if err := handle.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	result := waitSeatbeltCommand(t, handle)
	if !result.Quiescent {
		t.Fatalf("forking processes were not stopped: %+v", result)
	}
	requireNoSeatbeltMembers(t, result.GuardID)
}

func TestSeatbeltSignalsEachProcessOnce(t *testing.T) {
	handle := startSeatbeltCommand(t, `exec /usr/bin/perl -e '
		$| = 1; my $count = 0; $SIG{TERM} = sub { $count++ };
		print "$$\n"; my $end = time + 60; select undef, undef, undef, 0.05 until $count || time > $end;
		select undef, undef, undef, 0.2; print "$count\n"'`)
	readSeatbeltPID(t, handle.Stdout())
	if err := handle.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := readSeatbeltPID(t, handle.Stdout()); count != 1 {
		t.Fatalf("received SIGTERM %d times", count)
	}
	waitSeatbeltCommand(t, handle)
}

func TestSeatbeltStopsOnlyItsOwnCommand(t *testing.T) {
	cancelled := startSeatbeltCommand(t, `echo $$; exec sleep 60`)
	other := startSeatbeltCommand(t, `echo $$; exec sleep 60`)
	readSeatbeltPID(t, cancelled.Stdout())
	survivor := readSeatbeltPID(t, other.Stdout())
	if err := cancelled.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	if result := waitSeatbeltCommand(t, cancelled); !result.Quiescent {
		t.Fatalf("cancelled command was not stopped: %+v", result)
	}
	if err := syscall.Kill(survivor, 0); err != nil {
		t.Fatalf("another command was stopped too: %v", err)
	}
}

func TestSeatbeltIgnoresZombiesOfOtherPrograms(t *testing.T) {
	zombie := exec.Command("/usr/bin/true")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zombie.Wait() }()
	query, err := newSeatbeltProcessQuery("kingdom.command.test")
	if err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 0, func() error {
		scan, err := query.scan(0)
		if err == nil && !scan.vanished[zombie.Process.Pid] {
			err = errors.New("the unreaped process was not listed as vanished")
		}
		return err
	})
	if absent, err := query.signal(0); err != nil || !absent {
		t.Fatalf("an unrelated zombie kept a command from stopping: absent %t, error %v", absent, err)
	}
}

func TestSeatbeltScanProvesStopped(t *testing.T) {
	gone := func(pids ...int) seatbeltScan {
		scan := seatbeltScan{vanished: map[int]bool{}}
		for _, pid := range pids {
			scan.vanished[pid] = true
		}
		return scan
	}
	member := seatbeltScan{members: []int{7}}
	for _, test := range []struct {
		name              string
		previous, current seatbeltScan
		want              bool
	}{
		{"nothing found twice", gone(), gone(), true},
		{"old zombie", gone(1), gone(1), true},
		{"zombie was reaped", gone(1), gone(), true},
		{"process vanished between scans", gone(1), gone(1, 2), false},
		{"member before", member, gone(), false},
		{"member now", gone(), member, false},
	} {
		if got := test.current.provesStopped(test.previous); got != test.want {
			t.Errorf("%s: proves stopped = %t", test.name, got)
		}
	}
}

func TestSeatbeltUnreleasedCommandCountsAsRunning(t *testing.T) {
	// Before its release the first process is not sandboxed yet.
	first := exec.Command("/bin/sleep", "60")
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	pid := first.Process.Pid
	defer func() { _ = first.Process.Kill() }()
	identity, err := processIdentityToken(pid)
	if err != nil {
		t.Fatal(err)
	}
	token := macOSSandboxToken + strings.Repeat("0", 32)
	if ManagedProcessAbsent(pid, pid, identity, token) {
		t.Fatal("a command that waits for its release was reported as stopped")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- first.Wait() }()
	ownership := Ownership{ChildPID: pid, ChildIdentityToken: identity, TreeID: pid, TreeIdentityToken: token}
	if err := terminateAcknowledgedTree(ownership, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	<-stopped
	if !ManagedProcessAbsent(pid, pid, identity, token) {
		t.Fatal("a stopped command was reported as running")
	}
}

// ownSeatbeltCommand starts a command with a detached child from another test
// process, which stands in for Kingdom. It returns the command's ownership and
// a crash function that kills that owner and the guardian together, so neither
// can clean up.
func ownSeatbeltCommand(t *testing.T) (Ownership, func()) {
	t.Helper()
	const ownerFlag = "KINGDOM_TEST_SEATBELT_OWNER"
	if os.Getenv(ownerFlag) == "1" {
		started := startSeatbeltCommand(t, `/usr/bin/perl -MPOSIX -e 'exit 0 if fork; POSIX::setsid(); sleep 60' >/dev/null 2>&1; echo $$; exec sleep 60`)
		readSeatbeltPID(t, started.Stdout())
		if err := json.NewEncoder(os.Stdout).Encode(started.(*handle).ownership); err != nil {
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
	var ownership Ownership
	if err := json.NewDecoder(output).Decode(&ownership); err != nil {
		_ = owner.Process.Kill()
		_ = owner.Wait()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = owner.Process.Kill()
		_ = owner.Wait()
		_ = syscall.Kill(ownership.GuardianPID, syscall.SIGKILL)
		_ = terminateAcknowledgedTree(ownership, time.Second, time.Second)
	})
	crash := func() {
		t.Helper()
		// Each of the two stops the command when the other dies, so the owner
		// is paused before its guardian is killed. Pausing the guardian instead
		// does not work: once its owner dies, the kernel wakes it with SIGCONT
		// for its orphaned process group.
		if err := syscall.Kill(owner.Process.Pid, syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		const stopped = 4 // SSTOP in <sys/proc.h>
		testutil.Eventually(t, 0, func() error {
			if process, err := unix.SysctlKinfoProc("kern.proc.pid", owner.Process.Pid); err != nil || process.Proc.P_stat != stopped {
				return fmt.Errorf("the owner has not stopped yet: %v", err)
			}
			return nil
		})
		if err := syscall.Kill(ownership.GuardianPID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Fatal(err)
		}
		_ = owner.Process.Kill()
		_ = owner.Wait()
		// The guardian is reaped once its owner is gone.
		testutil.Eventually(t, 0, func() error {
			if alive, err := ProcessIdentityMatches(ownership.GuardianPID, ownership.GuardianIdentityToken); err != nil || alive {
				return fmt.Errorf("the guardian still runs: %v", err)
			}
			return nil
		})
	}
	return ownership, crash
}

// A command must be recognizable from its saved ownership alone, after both
// Kingdom and its guardian were killed.
func TestSeatbeltCommandIsFoundAfterCrash(t *testing.T) {
	ownership, crash := ownSeatbeltCommand(t)
	crash()
	absent := func() bool {
		return ManagedProcessAbsent(ownership.ChildPID, ownership.TreeID, ownership.ChildIdentityToken, ownership.TreeIdentityToken)
	}
	if absent() {
		t.Error("a running command was reported as stopped")
	}
	// The detached child alone must keep the command from counting as stopped.
	_ = syscall.Kill(ownership.ChildPID, syscall.SIGKILL)
	testutil.Eventually(t, 0, func() error {
		_, err := processIdentityToken(ownership.ChildPID)
		if err == nil {
			return errors.New("the first process still exists")
		}
		return nil
	})
	if absent() {
		t.Error("a command with a detached child was reported as stopped")
	}
	if err := terminateAcknowledgedTree(ownership, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	if !absent() {
		t.Fatal("a stopped command was reported as running")
	}
}

// After Kingdom and the guardian are killed, nothing stops a macOS command, so
// Kingdom stops it when it starts again. While the guardian still runs, the
// command is the guardian's to stop.
func TestSeatbeltOrphanedCommandIsStoppedOnceItsGuardianIsGone(t *testing.T) {
	ownership, crash := ownSeatbeltCommand(t)
	absent := func() bool {
		return ManagedProcessAbsent(ownership.ChildPID, ownership.TreeID, ownership.ChildIdentityToken, ownership.TreeIdentityToken)
	}
	if _, stopped, err := StopOrphanedCommand(ownership, time.Second, time.Second); err != nil || stopped || absent() {
		t.Fatalf("a command whose guardian still runs was stopped: stopped=%t absent=%t err=%v", stopped, absent(), err)
	}
	crash()
	if absent() {
		t.Fatal("the command ended with its guardian")
	}
	result, stopped, err := StopOrphanedCommand(ownership, time.Second, time.Second)
	if err != nil || !stopped || !result.Forced || !absent() {
		t.Fatalf("orphaned command: stopped=%t forced=%t absent=%t err=%v", stopped, result.Forced, absent(), err)
	}
	evidence, err := json.Marshal(wireStatus{Type: "result", Result: Result{Ownership: ownership, Forced: true, Quiescent: true, FailureCode: FailureGuardianLost, FailureText: result.FailureText}})
	if err != nil || result.EvidenceJSON != string(evidence) || result.EvidenceSHA256 != fmt.Sprintf("%x", sha256.Sum256(evidence)) {
		t.Fatalf("proof %s (%s), want %s: %v", result.EvidenceJSON, result.EvidenceSHA256, evidence, err)
	}
	// Proving it again signals nothing.
	if result, stopped, err := StopOrphanedCommand(ownership, time.Second, time.Second); err != nil || !stopped || result.Forced {
		t.Fatalf("a stopped command: stopped=%t forced=%t err=%v", stopped, result.Forced, err)
	}
}

func TestSeatbeltProcessTrackingFailureRefusesCommands(t *testing.T) {
	if librarySymbol("sandbox_check_without_implementation") != 0 {
		t.Fatal("a missing function was found")
	}
	if err := verifySeatbeltMembership("kingdom.command.test"); !errors.Is(err, errSeatbeltProcessTracking) {
		t.Fatalf("a process without the command's name may start it: %v", err)
	}
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	original := seatbeltCheckFunction
	defer func() { seatbeltCheckFunction = original }()
	for name, function := range map[string]uintptr{
		"missing":    0,
		"answers no": librarySymbol("getpid"), // Never zero, which means denied.
	} {
		seatbeltCheckFunction = func() uintptr { return function }
		if err := runner.ProbeSandbox(t.Context()); !errors.Is(err, errSeatbeltProcessTracking) {
			t.Errorf("%s: expected the probe to refuse shell commands, got %v", name, err)
		}
	}
	seatbeltCheckFunction = func() uintptr { return 0 }
	if ManagedProcessAbsent(1, 1, "identity", macOSSandboxToken+strings.Repeat("0", 32)) {
		t.Fatal("a command was reported as stopped without a way to check")
	}
}

// posix_spawn can give a child another sandbox. The kernel must refuse that
// inside a sandbox, or a child could drop its command's name and restrictions.
func TestSeatbeltRefusesChildWithAnotherSandbox(t *testing.T) {
	const childFlag = "KINGDOM_TEST_SEATBELT_SPAWN"
	if os.Getenv(childFlag) == "1" {
		if errno := spawnWithSandboxProfile(t, "no-network"); errno != syscall.EPERM {
			t.Fatalf("a sandboxed process started a child with another sandbox: %v", errno)
		}
		return
	}
	if errno := spawnWithSandboxProfile(t, "no-network"); errno != 0 {
		t.Fatalf("the check itself does not work outside a sandbox: %v", errno)
	}
	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil {
		t.Fatal(err)
	}
	handle := startSeatbeltCommand(t, childFlag+`=1 exec "$1" -test.run='^TestSeatbeltRefusesChildWithAnotherSandbox$' -test.v 2>&1`, executable)
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if result := waitSeatbeltCommand(t, handle); result.ExitCode != 0 || !strings.Contains(string(output), "--- PASS") {
		t.Fatalf("exit %d\n%s", result.ExitCode, output)
	}
}

func spawnWithSandboxProfile(t *testing.T, profile string) syscall.Errno {
	t.Helper()
	call := func(name string, args ...uintptr) syscall.Errno {
		function := librarySymbol(name)
		if function == 0 {
			t.Fatalf("%s is missing", name)
		}
		all := [9]uintptr{}
		copy(all[:], args)
		result, _, _ := syscall_syscall9(function, all[0], all[1], all[2], all[3], all[4], all[5], all[6], all[7], all[8])
		return syscall.Errno(int32(result))
	}
	text := func(value string) *byte {
		pointer, err := syscall.BytePtrFromString(value)
		if err != nil {
			t.Fatal(err)
		}
		return pointer
	}
	// libsystem_sandbox owns the layout and expects exactly this size.
	sandbox, attributes := make([]byte, 1104), new(uintptr)
	policy, name, path := text("Sandbox"), text(profile), text("/usr/bin/true")
	argv := &[2]*byte{path, nil}
	environment := &[1]*byte{nil}
	pid := new(int32)
	var pins runtime.Pinner
	defer pins.Unpin()
	for _, pointer := range []any{&sandbox[0], attributes, policy, name, path, argv, environment, pid} {
		pins.Pin(pointer)
	}
	call("sandbox_spawnattrs_init", uintptr(unsafe.Pointer(&sandbox[0])))
	call("sandbox_spawnattrs_setprofilename", uintptr(unsafe.Pointer(&sandbox[0])), uintptr(unsafe.Pointer(name)))
	call("posix_spawnattr_init", uintptr(unsafe.Pointer(attributes)))
	defer call("posix_spawnattr_destroy", uintptr(unsafe.Pointer(attributes)))
	if errno := call("posix_spawnattr_setmacpolicyinfo_np", uintptr(unsafe.Pointer(attributes)), uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&sandbox[0])), uintptr(len(sandbox))); errno != 0 {
		t.Fatalf("set sandbox profile: %v", errno)
	}
	errno := call("posix_spawn", uintptr(unsafe.Pointer(pid)), uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(attributes)), uintptr(unsafe.Pointer(argv)), uintptr(unsafe.Pointer(environment)))
	if errno == 0 {
		var status syscall.WaitStatus
		if _, err := syscall.Wait4(int(*pid), &status, 0, nil); err != nil || status.ExitStatus() != 0 {
			t.Fatalf("child with profile %q ended with %v, error %v", profile, status, err)
		}
	}
	return errno
}

func TestSeatbeltRefusesWaysAroundTheSandbox(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "outside")
	const notExecutable = 126
	for _, test := range []struct {
		name, script string
		exit         int
	}{
		{"nested sandbox", `/usr/bin/sandbox-exec -p '(version 1)(allow default)' /usr/bin/true`, 71},
		{"system daemon", `/usr/libexec/PlistBuddy -h`, notExecutable},
		{"background service", `/bin/launchctl submit -l kingdom.test.escape -- /usr/bin/touch "$1"`, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			handle := startSeatbeltCommand(t, test.script+` >/dev/null 2>&1`, marker)
			if result := waitSeatbeltCommand(t, handle); result.ExitCode != test.exit {
				t.Fatalf("exit %d, want %d", result.ExitCode, test.exit)
			}
		})
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a command started work outside its sandbox: %v", err)
	}
}
