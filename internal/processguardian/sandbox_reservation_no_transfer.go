//go:build !windows

package processguardian

func brokerReservationForGuardian(_ int, _ *SandboxSpec) ([]byte, error) {
	return nil, nil
}
