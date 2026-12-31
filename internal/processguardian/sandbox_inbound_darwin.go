package processguardian

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// inboundAddressHolds keeps a command's inbound port held on every address
// of this Mac but loopback. Seatbelt lets the command bind its port on any
// address and cannot filter connections by peer, and the [::] hold refuses
// only wildcard binds. An exact bind with address reuse beside that hold
// refuses the command's own bind of the same address, so the command can
// serve loopback only. The holds follow address changes through the route
// socket and a recheck every few seconds, for messages the socket dropped
// and addresses not yet ready. If the port is already taken on a new
// address, or the holds can no longer follow, failed reports it and the
// command is stopped.
type inboundAddressHolds struct {
	port      int
	addresses func() ([]networkAddress, error)
	routes    *os.File
	failures  chan string
	done      chan struct{}

	mu   sync.Mutex
	held map[networkAddress]*os.File
}

// networkAddress is an address of this Mac with its interface's index,
// which tells a link-local address on a recreated interface apart.
type networkAddress struct {
	ip    netip.Addr
	index int
}

func (a networkAddress) String() string {
	if a.ip.Is6() && a.ip.IsLinkLocalUnicast() {
		return a.ip.String() + "%" + fmt.Sprint(a.index)
	}
	return a.ip.String()
}

// inboundAddressRecheck bounds how long an address the route socket did not
// report, or the kernel would not bind yet, such as an IPv6 address still
// checking for duplicates, stays unheld. Listing the addresses is cheap.
const inboundAddressRecheck = 2 * time.Second

// holdInboundAddresses takes the command's inbound port on every current
// address before the command starts, and follows later ones until close.
func holdInboundAddresses(spec wireSpec) (*inboundAddressHolds, error) {
	sandbox := spec.Command.Sandbox
	if sandbox == nil || sandbox.InboundPort == nil {
		return nil, nil
	}
	return startInboundAddressHolds(sandbox.InboundPort.Port, networkAddresses)
}

func startInboundAddressHolds(port int, addresses func() ([]networkAddress, error)) (*inboundAddressHolds, error) {
	routes, err := openRouteSocket()
	if err != nil {
		return nil, err
	}
	holds := &inboundAddressHolds{
		port: port, addresses: addresses, routes: routes,
		failures: make(chan string, 1), done: make(chan struct{}), held: map[networkAddress]*os.File{},
	}
	if taken, err := holds.refresh(); err != nil || taken != nil {
		holds.close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("inbound port %d is already in use on %s", port, taken)
	}
	go holds.follow()
	return holds, nil
}

// failed reports why the inbound port can no longer be kept to loopback.
func (h *inboundAddressHolds) failed() <-chan string {
	if h == nil {
		return nil
	}
	return h.failures
}

func (h *inboundAddressHolds) close() {
	if h == nil {
		return
	}
	close(h.done)
	_ = h.routes.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, hold := range h.held {
		_ = hold.Close()
	}
	h.held = nil
}

// follow holds the port on each address that appears, until close or a
// failure.
func (h *inboundAddressHolds) follow() {
	changes := make(chan struct{}, 1)
	readFailed := make(chan error, 1)
	go func() {
		message := make([]byte, 2048)
		for {
			n, err := h.routes.Read(message)
			switch {
			case errors.Is(err, unix.ENOBUFS):
				// Messages were dropped; the next refresh finds what they said.
			case err != nil:
				readFailed <- err
				return
			case n < 4 || message[3] != unix.RTM_NEWADDR:
				// Every routing message starts with its length, version and
				// type (route(4)).
				continue
			}
			select {
			case changes <- struct{}{}:
			default:
			}
		}
	}()
	recheck := time.NewTicker(inboundAddressRecheck)
	defer recheck.Stop()
	for {
		select {
		case <-h.done:
			return
		case err := <-readFailed:
			select {
			case <-h.done:
			default:
				h.failures <- fmt.Sprintf("the route socket that follows this Mac's addresses failed: %v", err)
			}
			return
		case <-changes:
		case <-recheck.C:
		}
		taken, err := h.refresh()
		switch {
		case err != nil:
			h.failures <- fmt.Sprintf("the inbound port's holds cannot follow this Mac's addresses: %v", err)
			return
		case taken != nil:
			h.failures <- fmt.Sprintf("inbound port %d was taken on %s, outside loopback", h.port, taken)
			return
		}
	}
}

// refresh holds the port on every address not yet held, releases the holds
// of addresses that are gone, and returns an address where another socket
// has the port.
func (h *inboundAddressHolds) refresh() (*networkAddress, error) {
	addresses, err := h.addresses()
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		return nil, nil
	}
	current := make(map[networkAddress]bool, len(addresses))
	for _, address := range addresses {
		current[address] = true
	}
	for address, hold := range h.held {
		if !current[address] {
			_ = hold.Close()
			delete(h.held, address)
		}
	}
	for _, address := range addresses {
		if _, held := h.held[address]; held {
			continue
		}
		hold, err := holdAddressPort(address, h.port)
		switch {
		case errors.Is(err, unix.EADDRINUSE):
			return &address, nil
		case errors.Is(err, unix.EADDRNOTAVAIL):
			// Not ready or already gone; the next recheck tries again.
		case err != nil:
			return nil, err
		default:
			h.held[address] = hold
		}
	}
	return nil, nil
}

// holdAddressPort binds port on exactly address, without listening.
func holdAddressPort(address networkAddress, port int) (*os.File, error) {
	var family int
	var sockaddr unix.Sockaddr
	if address.ip.Is4() {
		family, sockaddr = unix.AF_INET, &unix.SockaddrInet4{Port: port, Addr: address.ip.As4()}
	} else {
		zone := uint32(0)
		if address.ip.IsLinkLocalUnicast() {
			zone = uint32(address.index)
		}
		family, sockaddr = unix.AF_INET6, &unix.SockaddrInet6{Port: port, Addr: address.ip.As16(), ZoneId: zone}
	}
	hold, err := newCloseOnExecSocket(family, unix.SOCK_STREAM, "inbound address hold")
	if err != nil {
		return nil, err
	}
	if err := unix.SetsockoptInt(int(hold.Fd()), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		_ = hold.Close()
		return nil, os.NewSyscallError("setsockopt SO_REUSEADDR", err)
	}
	if err := unix.Bind(int(hold.Fd()), sockaddr); err != nil {
		_ = hold.Close()
		return nil, err
	}
	return hold, nil
}

// networkAddresses lists this Mac's addresses that are not loopback
// addresses, on every interface: an alias on the loopback interface can
// still be reached from the network.
func networkAddresses() ([]networkAddress, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	var addresses []networkAddress
	for _, iface := range interfaces {
		assigned, err := iface.Addrs()
		if err != nil {
			return nil, fmt.Errorf("list the addresses of %s: %w", iface.Name, err)
		}
		for _, entry := range assigned {
			network, ok := entry.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(network.IP)
			if ip = ip.Unmap(); !ok || ip.IsLoopback() {
				continue
			}
			addresses = append(addresses, networkAddress{ip: ip, index: iface.Index})
		}
	}
	return addresses, nil
}

// openRouteSocket opens a routing socket that reports address changes. It
// is non-blocking, so closing it ends a pending read.
func openRouteSocket() (*os.File, error) {
	syscall.ForkLock.RLock()
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err == nil {
		unix.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, os.NewSyscallError("set the route socket non-blocking", err)
	}
	return os.NewFile(uintptr(fd), "route socket"), nil
}

func newCloseOnExecSocket(family, kind int, name string) (*os.File, error) {
	syscall.ForkLock.RLock()
	fd, err := unix.Socket(family, kind, unix.IPPROTO_TCP)
	if err == nil {
		unix.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	return os.NewFile(uintptr(fd), name), nil
}
