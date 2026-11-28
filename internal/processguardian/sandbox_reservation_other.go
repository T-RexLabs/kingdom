//go:build !darwin

package processguardian

import (
	"fmt"
	"os/exec"
)

func attachGuardianReservation(_ *exec.Cmd, sandbox *SandboxSpec) error {
	if sandbox != nil && sandbox.BrokerReservation != nil {
		return fmt.Errorf("broker listener reservation is only supported by the Darwin guardian")
	}
	return nil
}
