//go:build !darwin && !windows

package processguardian

import (
	"fmt"
	"os/exec"
)

func attachGuardianReservation(_ *exec.Cmd, sandbox *SandboxSpec) error {
	if sandbox == nil {
		return nil
	}
	if sandbox.BrokerReservation != nil || sandbox.BrokerPortHold != nil {
		return fmt.Errorf("broker listener reservation is unsupported by this guardian")
	}
	if holdsLoopbackPort(sandbox) {
		return fmt.Errorf("loopback port holds are only used on macOS")
	}
	return nil
}
