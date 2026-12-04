//go:build darwin || linux

package processguardian

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSandboxSetupFailureRetainsPrivateDiagnostic(t *testing.T) {
	detail := strings.Repeat("a", maxNativeSandboxSetupDetail)
	err := awaitUnixExec(strings.NewReader("E"+detail+"ignored"), true)
	if !errors.Is(err, errNativeSandboxSetup) || err.Error() != errNativeSandboxSetup.Error()+": "+detail {
		t.Fatalf("setup failure did not retain its bounded diagnostic: %v", err)
	}
}

func TestManagedProcessAbsentTreatsReusedProcessGroupIDAsAbsent(t *testing.T) {
	provider := exec.Command("sleep", "60")
	provider.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := provider.Start(); err != nil {
		t.Fatalf("start provider process group: %v", err)
	}
	t.Cleanup(func() {
		_ = provider.Process.Kill()
		_ = provider.Wait()
	})

	pid := provider.Process.Pid
	identity, err := processIdentityToken(pid)
	if err != nil {
		t.Fatalf("identify provider process: %v", err)
	}
	if ManagedProcessAbsent(pid, pid, identity, identity) {
		t.Fatal("matching live process group was reported absent")
	}
	if groupAbsent(pid) {
		t.Fatalf("current process group %d unexpectedly absent", pid)
	}
	if !ManagedProcessAbsent(pid, pid, "previous-process-generation", "previous-process-generation") {
		t.Fatal("live process group with a different leader generation was treated as the recorded provider tree")
	}
}

func TestAcknowledgedTreeTracksDescendantsOfUnreapedLeader(t *testing.T) {
	leader := exec.Command("/bin/sh", "-c", "read -r _; sleep 60 >/dev/null 2>&1 & echo started")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	release, err := leader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := leader.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	pid := leader.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	identity, err := processIdentityToken(pid)
	if err != nil {
		t.Fatal(err)
	}
	ownership := Ownership{ChildPID: pid, ChildIdentityToken: identity, TreeID: pid, TreeIdentityToken: identity}
	if _, err := io.WriteString(release, "go\n"); err != nil {
		t.Fatal(err)
	}
	// Output reaches EOF when the leader exits. Delaying Wait leaves it unreaped.
	if started, err := io.ReadAll(output); err != nil || string(started) != "started\n" {
		t.Fatalf("leader output %q, error %v", started, err)
	}
	if absent, err := acknowledgedTreeAbsent(ownership); err != nil || absent {
		t.Fatalf("tree with a live descendant: absent %t, error %v", absent, err)
	}
	if err := leader.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := terminateGroup(ownership, 100*time.Millisecond, time.Second); err != nil {
		t.Fatalf("terminate remaining descendant: %v", err)
	}
	if absent, err := acknowledgedTreeAbsent(ownership); err != nil || !absent {
		t.Fatalf("terminated tree: absent %t, error %v", absent, err)
	}
}

func TestRunnerStopsCommandThatClearsItsEnvironment(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: 100 * time.Millisecond, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runner.Start(t.Context(), shellCommand("exec env -i /bin/sh -c 'echo ready; exec sleep 60'"), func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ready := make([]byte, len("ready\n"))
	if _, err := io.ReadFull(handle.Stdout(), ready); err != nil {
		t.Fatal(err)
	}
	if err := handle.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := handle.Wait(t.Context())
	if err != nil || !result.Quiescent || !groupAbsent(result.TreeID) {
		t.Fatalf("quiescent %t, group absent %t, error %v", result.Quiescent, groupAbsent(result.TreeID), err)
	}
}

func TestTerminateAcknowledgedTreeDoesNotSignalReusedProcessGroupID(t *testing.T) {
	provider := exec.Command("sleep", "60")
	provider.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := provider.Start(); err != nil {
		t.Fatalf("start provider process group: %v", err)
	}
	t.Cleanup(func() {
		_ = provider.Process.Kill()
		_ = provider.Wait()
	})
	pid := provider.Process.Pid
	if groupAbsent(pid) {
		t.Fatalf("current process group %d unexpectedly absent", pid)
	}
	ownership := Ownership{
		ChildPID:           pid,
		ChildIdentityToken: "previous-process-generation",
		TreeID:             pid,
		TreeIdentityToken:  "previous-process-generation",
		Platform:           "unix_process_group",
	}
	if err := terminateAcknowledgedTree(ownership, 10*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("terminate stale process-group generation: %v", err)
	}
	if groupAbsent(pid) {
		t.Fatal("stale guard terminated the replacement process group")
	}
}
