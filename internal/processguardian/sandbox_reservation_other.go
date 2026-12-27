//go:build !darwin && !windows

package processguardian

import (
	"fmt"
	"os/exec"
	"slices"
)

func attachGuardianReservation(cmd *exec.Cmd, sandbox *SandboxSpec) error {
	if sandbox == nil {
		return nil
	}
	if sandbox.BrokerReservation != nil || sandbox.BrokerPortHold != nil {
		return fmt.Errorf("broker listener reservation is unsupported by this guardian")
	}
	if slices.ContainsFunc(sandbox.LoopbackPorts, func(grant LoopbackPort) bool { return grant.Hold != nil }) {
		return fmt.Errorf("loopback port holds are only used on macOS")
	}
	if inbound := sandbox.InboundPort; inbound != nil {
		if len(cmd.ExtraFiles)+3 != guardianFirstReservationFD {
			return fmt.Errorf("guardian reservation must follow the guardian IPC descriptors")
		}
		if err := validateInboundListener(inbound.Socket, inbound.Port); err != nil {
			return err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, inbound.Socket)
	}
	return nil
}
