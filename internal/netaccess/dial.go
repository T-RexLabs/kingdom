package netaccess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// Dialer resolves and connects under a Policy. It resolves names itself so
// the addresses it checks are the ones it dials, and checks each address
// again when it dials. Zero fields use the system's.
type Dialer struct {
	Lookup         func(context.Context, string) ([]netip.Addr, error)
	InterfaceAddrs func() ([]net.Addr, error)
	Dial           func(context.Context, string, string) (net.Conn, error)
}

// ErrUnreachable is a host that could not be found or connected to.
var ErrUnreachable = errors.New("could not be reached")

// unreachable says why a host could not be reached, in words people read.
type unreachable string

func (u unreachable) Error() string        { return string(u) }
func (u unreachable) Is(target error) bool { return target == ErrUnreachable }

// Resolve decides a host and returns the addresses it may be reached at. A
// refused host or address is a *Refusal; a host DNS doesn't know wraps
// ErrUnreachable.
func (d Dialer) Resolve(ctx context.Context, policy Policy, host string, port int) (Decision, []netip.Addr, error) {
	decision := policy.Decide(host, port)
	if !decision.Allowed {
		return decision, nil, &Refusal{Host: host, Port: port, Reason: decision.Reason, Entry: decision.Entry}
	}
	var addresses []netip.Addr
	if addr, err := netip.ParseAddr(RequestName(host)); err == nil {
		addresses = []netip.Addr{addr}
	} else if name := RequestName(host); name == "localhost" {
		// An app may listen on either loopback address.
		addresses = []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}
	} else {
		if addresses, err = d.lookup(ctx, name); err != nil || len(addresses) == 0 {
			return decision, nil, unreachable("no address was found for it")
		}
	}
	local, err := d.localAddresses()
	if err != nil {
		return decision, nil, err
	}
	for _, address := range addresses {
		if reason, entry := checkAddress(policy, decision, host, address, port, local); reason != "" {
			return decision, nil, &Refusal{Host: host, Port: port, Reason: reason, Entry: entry}
		}
	}
	return decision, addresses, nil
}

// Connect dials the first address that answers, checking each against this
// machine's addresses again, since they can change after Resolve.
func (d Dialer) Connect(ctx context.Context, policy Policy, decision Decision, host string, addresses []netip.Addr, port int) (net.Conn, error) {
	dial := d.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 4 * time.Second}).DialContext
	}
	for _, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		local, err := d.localAddresses()
		if err != nil {
			return nil, err
		}
		if reason, entry := checkAddress(policy, decision, host, address, port, local); reason != "" {
			return nil, &Refusal{Host: host, Port: port, Reason: reason, Entry: entry}
		}
		if connection, err := dial(ctx, "tcp", net.JoinHostPort(address.Unmap().String(), strconv.Itoa(port))); err == nil {
			return connection, nil
		}
	}
	return nil, unreachable("it didn't answer")
}

// checkAddress returns why host's address may not be reached, with the
// entry that would allow it, or "". This machine and private networks are
// reached only through an Allowed Hosts entry, and never at Kingdom's own
// ports; link-local addresses, where cloud metadata services live, never.
func checkAddress(policy Policy, decision Decision, host string, address netip.Addr, port int, local []netip.Addr) (string, string) {
	address = address.Unmap()
	switch {
	case address.Zone() != "" || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || slices.Contains(cloudMetadataAddresses, address):
		return "it resolves to a link-local or cloud metadata address", ""
	case address.IsUnspecified() || address.IsMulticast():
		return "it resolves to an address that names no host", ""
	case address.IsLoopback() || slices.Contains(local, address):
		if slices.Contains(policy.KingdomPorts, port) {
			return "it's Kingdom's own port", ""
		}
		if !decision.PortListed {
			return "it resolves to this machine: add it to Allowed Hosts with its port", allowEntry(net.JoinHostPort(RequestName(host), strconv.Itoa(port)))
		}
	case !publicAddress(address) && !decision.Listed:
		return "it resolves to a private address: add it to Allowed Hosts", allowEntry(RequestName(host))
	}
	return "", ""
}

func (d Dialer) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if d.Lookup != nil {
		return d.Lookup(ctx, host)
	}
	// An absolute name keeps the system resolver's search list out of policy.
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
}

func (d Dialer) localAddresses() ([]netip.Addr, error) {
	interfaceAddrs := d.InterfaceAddrs
	if interfaceAddrs == nil {
		interfaceAddrs = net.InterfaceAddrs
	}
	interfaces, err := interfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("enumerate this machine's addresses: %w", err)
	}
	local := make([]netip.Addr, 0, len(interfaces))
	for _, interfaceAddress := range interfaces {
		var ip net.IP
		switch address := interfaceAddress.(type) {
		case *net.IPNet:
			ip = address.IP
		case *net.IPAddr:
			ip = address.IP
		default:
			return nil, fmt.Errorf("unsupported interface address type %T", address)
		}
		if address, ok := netip.AddrFromSlice(ip); ok {
			local = append(local, address.Unmap())
		}
	}
	return local, nil
}

// Special-purpose addresses with global-unicast syntax are still outside the
// public boundary, CGNAT (which Tailscale uses) among them. IPv6 is limited to
// the public allocation.
var reservedAddresses = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var (
	publicIPv6 = netip.MustParsePrefix("2000::/3")
	// nat64 is the well-known NAT64 prefix, behind which a DNS64 network
	// gives an IPv4-only host an IPv6 address holding its IPv4 one.
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
)

func publicAddress(address netip.Addr) bool {
	if nat64.Contains(address) {
		embedded := address.As16()
		return publicAddress(netip.AddrFrom4([4]byte(embedded[12:])))
	}
	if !address.IsGlobalUnicast() || address.IsPrivate() || (address.Is6() && !publicIPv6.Contains(address)) {
		return false
	}
	for _, prefix := range reservedAddresses {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
