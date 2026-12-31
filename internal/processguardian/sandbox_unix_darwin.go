package processguardian

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// prepareSeatbeltExecDescriptors keeps stdio, the command's extra files on 3,
// 4, and so on, and the trusted helper's status pipe. Seatbelt does not revoke
// access to already-open files or sockets.
func prepareSeatbeltExecDescriptors(statusFD uintptr, extraFiles int) error {
	capacity, err := seatbeltDescriptorTable(nil)
	if err != nil {
		return err
	}
	if capacity == 0 {
		return fmt.Errorf("Seatbelt descriptor table is empty")
	}
	descriptors := make([]seatbeltDescriptor, capacity)
	count, err := seatbeltDescriptorTable(descriptors)
	if err != nil {
		return err
	}
	if count == 0 || count >= len(descriptors) {
		return fmt.Errorf("Seatbelt descriptor table changed during launch")
	}
	for _, descriptor := range descriptors[:count] {
		fd := uintptr(descriptor.number)
		if fd < uintptr(3+extraFiles) || fd == statusFD {
			continue
		}
		// Trusted runtime descriptors may close between enumeration and fcntl.
		// New descriptors opened by the Go runtime are already close-on-exec.
		if _, err := unix.FcntlInt(fd, unix.F_SETFD, unix.FD_CLOEXEC); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("close Seatbelt descriptor %d on exec: %w", fd, err)
		}
	}
	if err := keepCommandDescriptors(extraFiles); err != nil {
		return err
	}
	if _, err := unix.FcntlInt(statusFD, unix.F_SETFD, 0); err != nil {
		return fmt.Errorf("preserve Seatbelt readiness pipe: %w", err)
	}
	return nil
}

// These records match XNU's proc_fdinfo. PROC_PIDLISTFDS enumerates the actual
// open table, including entries above the current RLIMIT_NOFILE.
type seatbeltDescriptor struct {
	number int32
	typ    uint32
}

func seatbeltDescriptorTable(descriptors []seatbeltDescriptor) (int, error) {
	const (
		procInfoCallPIDInfo = 2
		procPIDListFDs      = 1
		recordSize          = unsafe.Sizeof(seatbeltDescriptor{})
	)
	bytesRead, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(os.Getpid()), procPIDListFDs, 0,
		uintptr(unsafe.Pointer(unsafe.SliceData(descriptors))), uintptr(len(descriptors))*recordSize)
	if errno != 0 {
		return 0, fmt.Errorf("enumerate Seatbelt descriptors: %w", errno)
	}
	if bytesRead%recordSize != 0 {
		return 0, fmt.Errorf("invalid Seatbelt descriptor table length %d", bytesRead)
	}
	return int(bytesRead / recordSize), nil
}

// attachGuardianReservation passes the guardian what keeps the command's
// Seatbelt port grants safe: the broker's listener and port hold, then one
// hold per loopback port, then the inbound port's hold. Seatbelt grants a port on every address of this
// Mac, so each granted port is held on every address for the command's life.
func attachGuardianReservation(cmd *exec.Cmd, sandbox *SandboxSpec) error {
	if sandbox == nil {
		return nil
	}
	if len(cmd.ExtraFiles)+3 != guardianFirstReservationFD {
		return fmt.Errorf("guardian reservation must follow the guardian IPC descriptors")
	}
	if sandbox.ProxyURL != "" {
		if sandbox.BrokerReservation == nil || sandbox.BrokerPortHold == nil {
			return fmt.Errorf("Seatbelt proxy requires a guardian-owned broker reservation")
		}
		if err := validateSeatbeltReservation(sandbox.BrokerReservation, sandbox.BrokerPortHold, sandbox.ProxyURL); err != nil {
			return err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, sandbox.BrokerReservation, sandbox.BrokerPortHold)
	}
	for _, grant := range sandbox.LoopbackPorts {
		if err := validatePortHold(grant.Hold, grant.Port); err != nil {
			return fmt.Errorf("Seatbelt loopback %w", err)
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, grant.Hold)
	}
	if inbound := sandbox.InboundPort; inbound != nil {
		if err := validatePortHold(inbound.Socket, inbound.Port); err != nil {
			return fmt.Errorf("Seatbelt inbound %w", err)
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, inbound.Socket)
	}
	return nil
}

// guardianReservationDescriptors counts the descriptors attachGuardianReservation
// adds.
func guardianReservationDescriptors(spec wireSpec) int {
	sandbox := spec.Command.Sandbox
	if sandbox == nil {
		return 0
	}
	count := len(sandbox.LoopbackPorts)
	if sandbox.ProxyURL != "" {
		count += 2
	}
	if sandbox.InboundPort != nil {
		count++
	}
	return count
}

// guardianReservation opens and checks the inherited reservation. The
// guardian keeps it, away from the command, until the command is proven
// stopped, so no grant can pass to another listener on its port.
func guardianReservation(spec wireSpec) ([]*os.File, error) {
	sandbox := spec.Command.Sandbox
	if sandbox == nil {
		return nil, nil
	}
	var files []*os.File
	open := func(name string) *os.File {
		fd := guardianFirstReservationFD + len(files)
		unix.CloseOnExec(fd)
		file := os.NewFile(uintptr(fd), name)
		files = append(files, file)
		return file
	}
	if sandbox.ProxyURL != "" {
		listener, portHold := open("guardian-broker-reservation"), open("guardian-broker-port-hold")
		if err := validateSeatbeltReservation(listener, portHold, sandbox.ProxyURL); err != nil {
			closeFiles(files...)
			return nil, err
		}
	}
	for _, grant := range sandbox.LoopbackPorts {
		if err := validatePortHold(open("guardian-loopback-port-hold"), grant.Port); err != nil {
			closeFiles(files...)
			return nil, fmt.Errorf("Seatbelt loopback %w", err)
		}
	}
	if inbound := sandbox.InboundPort; inbound != nil {
		if err := validatePortHold(open("guardian-inbound-port-hold"), inbound.Port); err != nil {
			closeFiles(files...)
			return nil, fmt.Errorf("Seatbelt inbound %w", err)
		}
	}
	return files, nil
}

// validateSeatbeltReservation checks that the reservation owns the broker port
// on every local address: the broker's listener on IPv4 loopback and a hold,
// bound but not listening, on the dual-stack wildcard address.
func validateSeatbeltReservation(listener, portHold *os.File, proxyURL string) error {
	endpoint, err := seatbeltBrokerAddress(proxyURL)
	if err != nil {
		return err
	}
	address, err := unix.Getsockname(int(listener.Fd()))
	if err != nil {
		return fmt.Errorf("identify Seatbelt broker reservation: %w", err)
	}
	if bound, ok := address.(*unix.SockaddrInet4); !ok || bound.Addr != [4]byte(endpoint.IP.To4()) || bound.Port != endpoint.Port {
		return fmt.Errorf("Seatbelt broker reservation does not own the proxy endpoint")
	}
	if listening, err := seatbeltSocketListening(listener); err != nil || !listening {
		return errors.Join(fmt.Errorf("Seatbelt broker reservation is not a listening socket"), err)
	}
	if err := validatePortHold(portHold, endpoint.Port); err != nil {
		return fmt.Errorf("Seatbelt broker %w", err)
	}
	return nil
}

// validatePortHold checks that hold owns port on every IPv4 and IPv6 address
// of this Mac without accepting connections: a dual-stack socket bound to
// [::]:port that is not listening. Seatbelt grants a port on every address,
// so each granted port needs one for the command's whole life.
func validatePortHold(hold *os.File, port int) error {
	if hold == nil {
		return fmt.Errorf("port hold for %d is missing", port)
	}
	address, err := unix.Getsockname(int(hold.Fd()))
	if err != nil {
		return fmt.Errorf("port hold for %d cannot be identified: %w", port, err)
	}
	if bound, ok := address.(*unix.SockaddrInet6); !ok || bound.Addr != [16]byte{} || bound.Port != port {
		return fmt.Errorf("port hold does not own port %d on every address", port)
	}
	if v6only, err := unix.GetsockoptInt(int(hold.Fd()), unix.IPPROTO_IPV6, unix.IPV6_V6ONLY); err != nil || v6only != 0 {
		return errors.Join(fmt.Errorf("port hold for %d does not cover IPv4", port), err)
	}
	if listening, err := seatbeltSocketListening(hold); err != nil || listening {
		return errors.Join(fmt.Errorf("port hold for %d accepts connections", port), err)
	}
	return nil
}

func seatbeltSocketListening(socket *os.File) (bool, error) {
	info, err := unix.GetsockoptTCPConnectionInfo(int(socket.Fd()), unix.IPPROTO_TCP, unix.TCP_CONNECTION_INFO)
	if err != nil {
		return false, fmt.Errorf("inspect Seatbelt socket: %w", err)
	}
	const tcpListen = 1 // XNU TCPS_LISTEN.
	return info.State == tcpListen, nil
}

// The Darwin backend uses the shared, gated launch.
func runNativeUnixGuardian(wireSpec, *os.File, *os.File, *os.File, *os.File, *os.File, []*os.File, []*os.File) (bool, error) {
	return false, nil
}
