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

// listenBrokerTCP finds a port that no IPv4 socket uses, holds it on the
// dual-stack wildcard address [::], which covers every IPv4 and IPv6 address
// of this Mac, and listens on IPv4 loopback at that port. Seatbelt can grant a
// port only on every address ("localhost:P"). While the hold is open, the
// kernel refuses that port to other wildcard and loopback listeners, with or
// without address reuse. A listener can still take it on one exact address
// other than 127.0.0.1 with address reuse. The broker's own listener shares
// the port because Go's listeners set SO_REUSEADDR.
func listenBrokerTCP(ctx context.Context) (net.Listener, *os.File, error) {
	var err error
	for range brokerPortAttempts {
		var listener net.Listener
		var hold *os.File
		listener, hold, err = listenOnFreePort(ctx)
		if !errors.Is(err, syscall.EADDRINUSE) {
			return listener, hold, err
		}
	}
	return nil, nil, err
}

// brokerPortAttempts bounds the search for a port. The IPv4 probe cannot see
// IPv6-only sockets, such as outgoing IPv6 connections, so the hold's bind
// can find its port taken; a loopback listener bound in the meantime refuses
// the broker's own. Both fail closed, and the next port is tried.
const brokerPortAttempts = 16

func listenOnFreePort(ctx context.Context) (net.Listener, *os.File, error) {
	// The kernel picks an IPv6 port without regard to IPv4 sockets, and an
	// address-reusing loopback listener would share a port with an IPv4
	// server on the wildcard or a network address. An IPv4 wildcard bind
	// without address reuse picks a port that no IPv4 socket uses. It stays
	// open until the hold and the listener own the port.
	probe, err := newBrokerSocket(unix.AF_INET, "sandbox HTTPS broker port probe")
	if err != nil {
		return nil, nil, err
	}
	defer probe.Close()
	if err := unix.Bind(int(probe.Fd()), &unix.SockaddrInet4{}); err != nil {
		return nil, nil, os.NewSyscallError("bind", err)
	}
	address, err := unix.Getsockname(int(probe.Fd()))
	if err != nil {
		return nil, nil, os.NewSyscallError("getsockname", err)
	}
	bound, ok := address.(*unix.SockaddrInet4)
	if !ok || bound.Port == 0 {
		return nil, nil, fmt.Errorf("sandbox HTTPS broker port probe has no port")
	}
	hold, err := newBrokerSocket(unix.AF_INET6, "sandbox HTTPS broker port hold")
	if err != nil {
		return nil, nil, err
	}
	if err := bindPortHold(int(hold.Fd()), bound.Port); err != nil {
		_ = hold.Close()
		return nil, nil, err
	}
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp4", "127.0.0.1:"+strconv.Itoa(bound.Port))
	if err != nil {
		_ = hold.Close()
		return nil, nil, err
	}
	return listener, hold, nil
}

func newBrokerSocket(family int, name string) (*os.File, error) {
	syscall.ForkLock.RLock()
	fd, err := unix.Socket(family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err == nil {
		unix.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func bindPortHold(fd, port int) error {
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 0); err != nil {
		return os.NewSyscallError("setsockopt IPV6_V6ONLY", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet6{Port: port}); err != nil {
		return os.NewSyscallError("bind", err)
	}
	return nil
}

func duplicatePortHold(hold *os.File) (*os.File, error) {
	return duplicateDescriptor(hold.Fd(), hold.Name())
}
