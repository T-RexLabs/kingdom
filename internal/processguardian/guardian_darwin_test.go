package processguardian

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"kingdom/internal/testutil"
)

// macOS refuses to signal a group whose only process has exited but is not yet
// reaped. Its guardian reaps it, so stopping the group must wait for that.
func TestTerminateGroupWaitsForAnExitedLeaderToBeReaped(t *testing.T) {
	leader := exec.Command("/bin/sh", "-c", "read line")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := leader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	pid := leader.Process.Pid
	reaped := make(chan struct{})
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-reaped
	})
	identity, err := processIdentityToken(pid)
	if err != nil {
		t.Fatal(err)
	}
	ownership := Ownership{ChildPID: pid, ChildIdentityToken: identity, TreeID: pid, TreeIdentityToken: identity}
	_ = input.Close()
	testutil.Eventually(t, 0, func() error {
		if err := syscall.Kill(-pid, 0); !errors.Is(err, syscall.EPERM) {
			return errors.New("the leader has not exited yet")
		}
		return nil
	})
	go func() {
		defer close(reaped)
		time.Sleep(200 * time.Millisecond)
		_ = leader.Wait()
	}()
	if err := terminateGroup(ownership, 100*time.Millisecond, time.Second); err != nil {
		t.Fatalf("stop a group whose leader exited: %v", err)
	}
}
