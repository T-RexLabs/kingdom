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
// socket; a new address whose port is already taken means the command
// listens there, and exposed reports it.
type inboundAddressHolds struct {
	port      int
	addresses func() ([]netip.Addr, error)
	routes    *os.File
	exposures chan string
	done      chan struct{}

	mu      sync.Mutex
	held    map[netip.Addr]*os.File
	pending bool
}

// inboundAddressRetry is how soon an address the kernel would not bind yet,
// such as an IPv6 address still checking for duplicates, is tried again.
const inboundAddressRetry = time.Second

// holdInboundAddresses takes the command's inbound port on every current
// address before the command starts, and follows later ones until close.
func holdInboundAddresses(spec wireSpec) (*inboundAddressHolds, error) {
	sandbox := spec.Command.Sandbox
	if sandbox == nil || sandbox.InboundPort == nil {
		return nil, nil
	}
	return startInboundAddressHolds(sandbox.InboundPort.Port, networkAddresses)
}

func startInboundAddressHolds(port int, addresses func() ([]netip.Addr, error)) (*inboundAddressHolds, error) {
	routes, err := openRouteSocket()
	if err != nil {
		return nil, err
	}
	holds := &inboundAddressHolds{
		port: port, addresses: addresses, routes: routes,
		exposures: make(chan string, 1), done: make(chan struct{}), held: map[netip.Addr]*os.File{},
	}
	if taken, err := holds.refresh(); err != nil || taken.IsValid() {
		holds.close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("inbound port %d is already in use on %s", port, taken)
	}
	go holds.follow()
	return holds, nil
}

// exposed reports an address where the command listens beyond loopback.
func (h *inboundAddressHolds) exposed() <-chan string {
	if h == nil {
		return nil
	}
	return h.exposures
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

// follow takes the port on each address that appears, until close.
func (h *inboundAddressHolds) follow() {
	changes := make(chan struct{}, 1)
	go func() {
		message := make([]byte, 2048)
		for {
			n, err := h.routes.Read(message)
			if err != nil {
				return
			}
			// Every routing message starts with its length, version and
			// type (route(4)).
			if n >= 4 && message[3] == unix.RTM_NEWADDR {
				select {
				case changes <- struct{}{}:
				default:
				}
			}
		}
	}()
	retry := time.NewTimer(inboundAddressRetry)
	defer retry.Stop()
	h.mu.Lock()
	if !h.pending {
		retry.Stop()
	}
	h.mu.Unlock()
	for {
		select {
		case <-h.done:
			return
		case <-changes:
		case <-retry.C:
		}
		taken, err := h.refresh()
		if taken.IsValid() {
			h.exposures <- fmt.Sprintf("the command listened on %s beyond loopback", net.JoinHostPort(taken.String(), fmt.Sprint(h.port)))
			return
		}
		h.mu.Lock()
		pending := h.pending || err != nil
		h.mu.Unlock()
		if pending {
			retry.Reset(inboundAddressRetry)
		}
	}
}

// refresh holds the port on every address not yet held and returns one
// whose port another socket has.
func (h *inboundAddressHolds) refresh() (netip.Addr, error) {
	addresses, err := h.addresses()
	if err != nil {
		return netip.Addr{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		return netip.Addr{}, nil
	}
	h.pending = false
	for _, address := range addresses {
		if _, held := h.held[address]; held {
			continue
		}
		hold, err := holdAddressPort(address, h.port)
		switch {
		case errors.Is(err, unix.EADDRINUSE):
			return address, nil
		case errors.Is(err, unix.EADDRNOTAVAIL):
			h.pending = true
		case err != nil:
			return netip.Addr{}, err
		default:
			h.held[address] = hold
		}
	}
	return netip.Addr{}, nil
}

// holdAddressPort binds port on exactly address, without listening.
func holdAddressPort(address netip.Addr, port int) (*os.File, error) {
	var family int
	var sockaddr unix.Sockaddr
	if address.Is4() {
		family, sockaddr = unix.AF_INET, &unix.SockaddrInet4{Port: port, Addr: address.As4()}
	} else {
		zone := uint32(0)
		if name := address.Zone(); name != "" {
			iface, err := net.InterfaceByName(name)
			if err != nil {
				return nil, unix.EADDRNOTAVAIL // The interface is gone.
			}
			zone = uint32(iface.Index)
		}
		family, sockaddr = unix.AF_INET6, &unix.SockaddrInet6{Port: port, Addr: address.As16(), ZoneId: zone}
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

// networkAddresses lists this Mac's addresses outside its loopback
// interfaces.
func networkAddresses() ([]netip.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	var addresses []netip.Addr
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		assigned, err := iface.Addrs()
		if err != nil {
			return nil, fmt.Errorf("list the addresses of %s: %w", iface.Name, err)
		}
		for _, entry := range assigned {
			network, ok := entry.(*net.IPNet)
			if !ok {
				continue
			}
			address, ok := netip.AddrFromSlice(network.IP)
			if !ok || address.IsLoopback() {
				continue
			}
			address = address.Unmap()
			if address.Is6() && address.IsLinkLocalUnicast() {
				address = address.WithZone(iface.Name)
			}
			addresses = append(addresses, address)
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
