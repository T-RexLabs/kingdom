package processguardian

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// guardianReservation opens the inbound port's listener, the only
// reservation a Linux guardian inherits: its relay reaches exact loopback
// endpoints for everything else.
func guardianReservation(spec wireSpec) ([]*os.File, error) {
	sandbox := spec.Command.Sandbox
	if sandbox == nil || sandbox.InboundPort == nil {
		return nil, nil
	}
	unix.CloseOnExec(guardianFirstReservationFD)
	listener := os.NewFile(guardianFirstReservationFD, "guardian-inbound-listener")
	if err := validateInboundListener(listener, sandbox.InboundPort.Port); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return []*os.File{listener}, nil
}

func guardianReservationDescriptors(spec wireSpec) int {
	if spec.Command.Sandbox != nil && spec.Command.Sandbox.InboundPort != nil {
		return 1
	}
	return 0
}

// validateInboundListener checks that socket listens on exactly
// 127.0.0.1:port, so the relay serves the host's loopback only.
func validateInboundListener(socket *os.File, port int) error {
	if socket == nil {
		return fmt.Errorf("inbound port %d needs its listener", port)
	}
	address, err := unix.Getsockname(int(socket.Fd()))
	if err != nil {
		return fmt.Errorf("identify the inbound port %d listener: %w", port, err)
	}
	if bound, ok := address.(*unix.SockaddrInet4); !ok || bound.Addr != [4]byte{127, 0, 0, 1} || bound.Port != port {
		return fmt.Errorf("inbound port listener is not on 127.0.0.1:%d", port)
	}
	if listening, err := unix.GetsockoptInt(int(socket.Fd()), unix.SOL_SOCKET, unix.SO_ACCEPTCONN); err != nil || listening != 1 {
		return fmt.Errorf("inbound port %d socket is not listening", port)
	}
	return nil
}
