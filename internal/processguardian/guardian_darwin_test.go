package processguardian

import (
	"errors"
	"os/exec"
	"sync"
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
	reap, reaped := make(chan struct{}), make(chan struct{})
	startReap := sync.OnceFunc(func() { close(reap) })
	go func() {
		defer close(reaped)
		<-reap
		_ = leader.Wait()
	}()
	t.Cleanup(func() {
		_ = leader.Process.Kill()
		startReap()
		<-reaped
	})
	pid := leader.Process.Pid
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
	if refused, err := signalGroup(pid, syscall.SIGTERM); refused == nil || err != nil {
		t.Fatalf("signal a group whose leader exited: refused %v, error %v", refused, err)
	}
	time.AfterFunc(200*time.Millisecond, startReap)
	if err := terminateGroup(ownership, 100*time.Millisecond, time.Second); err != nil {
		t.Fatalf("stop a group whose leader exited: %v", err)
	}
}
