package commandsandbox

import (
	"errors"
	"net"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"

	"kingdom/internal/netaccess"
)

// Seatbelt grants the broker port on every address of the Mac, so while the
// broker or its reservation lives no other wildcard or loopback listener may
// take that port, over IPv4 or IPv6, with or without address reuse.
func TestBrokerPortHoldCoversEveryLocalAddress(t *testing.T) {
	broker, proxy := startTestBroker(t, t.Context(), Options{Policy: limitedTo(t, approvedHost), dialer: netaccess.Dialer{Lookup: publicLookup}})
	port, err := strconv.Atoi(proxy.Port())
	if err != nil {
		t.Fatal(err)
	}
	reservation, portHold, err := broker.DuplicateReservation()
	if err != nil {
		t.Fatal(err)
	}
	if portHold == nil {
		t.Fatal("macOS broker reservation has no port hold")
	}
	bound, err := unix.Getsockname(int(portHold.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if address, ok := bound.(*unix.SockaddrInet6); !ok || address.Addr != [16]byte{} || address.Port != port {
		t.Fatalf("port hold is not the IPv6 wildcard on the broker port: %#v", bound)
	}
	mappedLoopback := [16]byte{10: 0xff, 11: 0xff, 12: 127, 15: 1}
	attempts := []portBind{
		{unix.AF_INET, &unix.SockaddrInet4{Port: port}, false, false},
		{unix.AF_INET, &unix.SockaddrInet4{Port: port}, true, false},
		{unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: port}, false, false},
		{unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: port}, true, false},
		// Node's and Go's listen(port) binds the dual-stack wildcard.
		{unix.AF_INET6, &unix.SockaddrInet6{Port: port}, false, false},
		{unix.AF_INET6, &unix.SockaddrInet6{Port: port}, true, false},
		{unix.AF_INET6, &unix.SockaddrInet6{Port: port}, true, true},
		{unix.AF_INET6, &unix.SockaddrInet6{Addr: mappedLoopback, Port: port}, true, false},
	}
	if local := nonloopbackIPv4(t); local != nil {
		attempts = append(attempts, portBind{unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte(local), Port: port}, false, false})
	}
	assertBinds := func(want error) {
		t.Helper()
		for _, try := range attempts {
			if err := try.bind(); !errors.Is(err, want) {
				t.Fatalf("bind %#v (SO_REUSEADDR %t, IPV6_V6ONLY %t): got %v, want %v", try.address, try.reuse, try.v6only, err, want)
			}
		}
	}
	assertBinds(unix.EADDRINUSE)
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	assertBinds(unix.EADDRINUSE)
	if err := errors.Join(reservation.Close(), portHold.Close()); err != nil {
		t.Fatal(err)
	}
	assertBinds(nil)
}

type portBind struct {
	family  int
	address unix.Sockaddr
	reuse   bool
	v6only  bool
}

func (b portBind) bind() error {
	fd, err := unix.Socket(b.family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if b.reuse {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
			return err
		}
	}
	if b.family == unix.AF_INET6 {
		v6only := 0
		if b.v6only {
			v6only = 1
		}
		if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, v6only); err != nil {
			return err
		}
	}
	return unix.Bind(fd, b.address)
}

func nonloopbackIPv4(t *testing.T) net.IP {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() {
			return network.IP.To4()
		}
	}
	return nil
}

// The broker's port must be free on every IPv4 address. A host server that
// already listens on the wildcard or a network address at that port would
// otherwise share it with the broker's loopback listener, and Seatbelt's
// "localhost:P" grant would let the command reach that server. An IPv6-only
// socket at that port only makes the broker try another one.
func TestReservedLoopbackPortAvoidsPortsInUse(t *testing.T) {
	first, err := unix.SysctlUint32("net.inet.ip.portrange.first")
	if err != nil {
		t.Fatal(err)
	}
	last, err := unix.SysctlUint32("net.inet.ip.portrange.last")
	if err != nil {
		t.Fatal(err)
	}
	type socket struct {
		family  int
		address unix.Sockaddr
		v6only  bool
	}
	slots := []socket{
		{unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}, false},
		{unix.AF_INET, &unix.SockaddrInet4{}, false},
		{unix.AF_INET6, &unix.SockaddrInet6{}, false},
		{unix.AF_INET6, &unix.SockaddrInet6{}, true},
		{unix.AF_INET6, &unix.SockaddrInet6{Addr: [16]byte{15: 1}}, true},
	}
	if local := nonloopbackIPv4(t); local != nil {
		slots = append(slots, socket{unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte(local)}, false})
	}
	// The kernel hands out dynamic ports in sequence, so occupy the ports
	// after the next one it would pick, leaving one in each cycle free.
	next := nextDynamicPort(t)
	taken := map[int]bool{}
	for offset := range 100 * (len(slots) + 1) {
		port := int(first) + (next-int(first)+offset)%(int(last)-int(first)+1)
		if offset%(len(slots)+1) == len(slots) {
			continue
		}
		slot := slots[offset%(len(slots)+1)]
		var address unix.Sockaddr
		switch template := slot.address.(type) {
		case *unix.SockaddrInet4:
			address = &unix.SockaddrInet4{Addr: template.Addr, Port: port}
		case *unix.SockaddrInet6:
			address = &unix.SockaddrInet6{Addr: template.Addr, Port: port}
		}
		fd, err := unix.Socket(slot.family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(fd) })
		if slot.family == unix.AF_INET6 {
			v6only := 0
			if slot.v6only {
				v6only = 1
			}
			if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, v6only); err != nil {
				t.Fatal(err)
			}
		}
		if unix.Bind(fd, address) == nil && unix.Listen(fd, 1) == nil {
			taken[port] = true
		}
	}
	for range 40 {
		listener, hold, err := ReserveLoopbackPort(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		_ = hold.Close()
		if taken[port] {
			t.Fatalf("reservation took port %d, which another socket already listens on", port)
		}
	}
}

func nextDynamicPort(t *testing.T) int {
	t.Helper()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrInet4{}); err != nil {
		t.Fatal(err)
	}
	address, err := unix.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return address.(*unix.SockaddrInet4).Port + 1
}
