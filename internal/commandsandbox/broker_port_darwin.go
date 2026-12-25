package commandsandbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// brokerPortAttempts bounds the search for a port that is free on IPv4
// loopback too. The kernel picks the hold's port among those IPv6 leaves free,
// and an IPv4 loopback socket can already use it.
const brokerPortAttempts = 16

// listenBrokerTCP holds a free port on the dual-stack wildcard address [::],
// which covers every IPv4 and IPv6 address of this Mac, and then listens on
// IPv4 loopback at that port. Seatbelt can grant a port only on every address
// ("localhost:P"). While the hold is open, the kernel refuses that port to
// other wildcard and loopback listeners, with or without address reuse. A
// listener can still take it on one exact non-loopback address with address
// reuse. The broker's own listener shares the port because Go's listeners
// set SO_REUSEADDR. The hold must be bound first: once a loopback listener
// has the port, the hold cannot bind it without address reuse, and a hold
// with address reuse would not refuse other listeners.
func listenBrokerTCP(ctx context.Context) (net.Listener, *os.File, error) {
	var err error
	for range brokerPortAttempts {
		var listener net.Listener
		var hold *os.File
		listener, hold, err = listenOnHeldPort(ctx)
		if !errors.Is(err, syscall.EADDRINUSE) {
			return listener, hold, err
		}
	}
	return nil, nil, err
}

func listenOnHeldPort(ctx context.Context) (net.Listener, *os.File, error) {
	syscall.ForkLock.RLock()
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err == nil {
		unix.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, os.NewSyscallError("socket", err)
	}
	hold := os.NewFile(uintptr(fd), "sandbox HTTPS broker port hold")
	port, err := bindPortHold(fd)
	if err != nil {
		_ = hold.Close()
		return nil, nil, err
	}
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		_ = hold.Close()
		return nil, nil, err
	}
	return listener, hold, nil
}

func bindPortHold(fd int) (int, error) {
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 0); err != nil {
		return 0, os.NewSyscallError("setsockopt IPV6_V6ONLY", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet6{}); err != nil {
		return 0, os.NewSyscallError("bind", err)
	}
	address, err := unix.Getsockname(fd)
	if err != nil {
		return 0, os.NewSyscallError("getsockname", err)
	}
	bound, ok := address.(*unix.SockaddrInet6)
	if !ok || bound.Port == 0 {
		return 0, fmt.Errorf("sandbox HTTPS broker port hold has no port")
	}
	return bound.Port, nil
}

func duplicatePortHold(hold *os.File) (*os.File, error) {
	return duplicateDescriptor(hold.Fd(), hold.Name())
}
