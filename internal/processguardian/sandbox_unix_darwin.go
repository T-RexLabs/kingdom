package processguardian

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Descriptors 3 through 8 carry the ordinary Unix guardian IPC.
const guardianBrokerReservationFD = 9

// prepareSeatbeltExecDescriptors keeps stdio and the trusted helper's status
// pipe. Seatbelt does not revoke access to already-open files or sockets.
func prepareSeatbeltExecDescriptors(statusFD uintptr) error {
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
		if fd <= 2 || fd == statusFD {
			continue
		}
		// Trusted runtime descriptors may close between enumeration and fcntl.
		// New descriptors opened by the Go runtime are already close-on-exec.
		if _, err := unix.FcntlInt(fd, unix.F_SETFD, unix.FD_CLOEXEC); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("close Seatbelt descriptor %d on exec: %w", fd, err)
		}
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
