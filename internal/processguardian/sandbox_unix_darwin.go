package processguardian

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// Descriptors 3 through 8 carry the ordinary Unix guardian IPC.
const guardianBrokerReservationFD = 9

func attachGuardianReservation(cmd *exec.Cmd, sandbox *SandboxSpec) error {
	if sandbox == nil || sandbox.ProxyURL == "" {
		return nil
	}
	if sandbox.BrokerReservation == nil || len(cmd.ExtraFiles)+3 != guardianBrokerReservationFD {
		return fmt.Errorf("Seatbelt proxy requires a guardian-owned broker reservation")
	}
	if err := validateSeatbeltReservation(sandbox.BrokerReservation, sandbox.ProxyURL); err != nil {
		return err
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, sandbox.BrokerReservation)
	return nil
}

func guardianReservation(spec wireSpec) (*os.File, error) {
	if spec.Command.Sandbox == nil || spec.Command.Sandbox.ProxyURL == "" {
		return nil, nil
	}
	reservation := os.NewFile(guardianBrokerReservationFD, "guardian-broker-reservation")
	if err := validateSeatbeltReservation(reservation, spec.Command.Sandbox.ProxyURL); err != nil {
		_ = reservation.Close()
		return nil, err
	}
	unix.CloseOnExec(guardianBrokerReservationFD)
	return reservation, nil
}

func validateSeatbeltReservation(reservation *os.File, proxyURL string) error {
	endpoint, err := url.Parse(proxyURL)
	if err != nil {
		return fmt.Errorf("parse Seatbelt broker endpoint")
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("invalid Seatbelt broker port")
	}
	address, err := unix.Getsockname(int(reservation.Fd()))
	if err != nil {
		return fmt.Errorf("identify Seatbelt broker reservation: %w", err)
	}
	bound, ok := address.(*unix.SockaddrInet4)
	if !ok || bound.Addr != [4]byte{127, 0, 0, 1} || bound.Port != port {
		return fmt.Errorf("Seatbelt broker reservation does not own the exact proxy endpoint")
	}
	accepting, err := unix.GetsockoptInt(int(reservation.Fd()), unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil || accepting != 1 {
		return fmt.Errorf("Seatbelt broker reservation is not a listening socket")
	}
	return nil
}

// The Darwin backend uses the shared, gated Unix process group.
func runNativeUnixGuardian(wireSpec, *os.File, *os.File, *os.File, *os.File, *os.File) (bool, error) {
	return false, nil
}

func terminateNativeUnixTree(Ownership, time.Duration, time.Duration) (bool, error) {
	return false, nil
}

func nativeUnixTreeAbsent(Ownership) (bool, bool, error) {
	return false, false, nil
}
