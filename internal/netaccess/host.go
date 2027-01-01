// Package netaccess decides which hosts agents' network traffic may reach.
package netaccess

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Host is one Allowed Hosts entry: a host name or IP address, and the one
// port it allows, or every port when Port is 0. Loopback addresses are named
// localhost and always carry a port, since a local app is reached on its own
// port.
type Host struct {
	Name string
	Port int
}

// localSuffixes are the special-use names that only ever resolve on a local
// network (RFC 6762, RFC 8375, ICANN's .internal), plus the common .lan.
var localSuffixes = []string{".local", ".internal", ".home.arpa", ".lan"}

// cloudMetadataHosts serve a cloud machine's credentials and are never
// reachable, whatever the list says. Most live at link-local addresses,
// which are refused as a whole; these are the ones that don't.
var cloudMetadataHosts = map[string]bool{"metadata.google.internal": true, "metadata": true}

var cloudMetadataAddresses = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),   // AWS over IPv6
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
}

// sharedAddressSpace is CGNAT's range, which Tailscale and other overlay
// networks use for the machines of a private network.
var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

// ParseHost reads an entry as people write it: a host name, an address, either
// with a port, or a pasted http or https URL, whose path is ignored. It
// returns the canonical entry, or an error that says how to write it.
func ParseHost(entry string) (Host, error) {
	value := strings.ToLower(strings.TrimSpace(entry))
	if scheme, rest, ok := strings.Cut(value, "://"); ok {
		if scheme != "http" && scheme != "https" {
			return Host{}, errors.New("only http and https addresses can be allowed")
		}
		value = rest
	}
	if i := strings.IndexAny(value, "/?#"); i >= 0 {
		value = value[:i]
	}
	if value == "" {
		return Host{}, errors.New("enter a host, such as docs.example.com or localhost:3000")
	}
	if strings.Contains(value, "@") {
		return Host{}, errors.New("leave out the user name: enter only the host")
	}
	name, port, err := splitPort(value)
	if err != nil {
		return Host{}, err
	}
	name = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(name, "["), "]"), ".")
	if addr, err := netip.ParseAddr(name); err == nil {
		return addressHost(addr.Unmap(), port)
	}
	if err := checkHostname(name); err != nil {
		return Host{}, err
	}
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return loopbackHost(port)
	}
	if cloudMetadataHosts[name] {
		return Host{}, errors.New("a cloud machine's metadata service can never be allowed")
	}
	return Host{Name: name, Port: port}, nil
}

func splitPort(value string) (string, int, error) {
	host, rawPort, err := net.SplitHostPort(value)
	if err != nil {
		// No port, or a bare IPv6 address, whose colons are not a port.
		return value, 0, nil
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || strings.Trim(rawPort, "0123456789") != "" || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("%q is not a port: use a number from 1 to 65535", rawPort)
	}
	return host, port, nil
}

func addressHost(addr netip.Addr, port int) (Host, error) {
	switch {
	case addr.Zone() != "":
		return Host{}, errors.New("leave out the zone: enter the address alone")
	case addr.IsLoopback():
		return loopbackHost(port)
	case addr.IsLinkLocalUnicast() || slices.Contains(cloudMetadataAddresses, addr):
		return Host{}, errors.New("link-local and cloud metadata addresses can never be allowed")
	case addr.IsUnspecified() || addr.IsMulticast() || addr == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		return Host{}, errors.New("that address names no single host")
	}
	return Host{Name: addr.String(), Port: port}, nil
}

func loopbackHost(port int) (Host, error) {
	if port == 0 {
		return Host{}, errors.New("add the port your local app listens on, such as localhost:3000")
	}
	// A command's sandbox can't relay a privileged port on Linux.
	if port < 1024 {
		return Host{}, errors.New("a local app must listen on port 1024 or higher for agents to reach it")
	}
	return Host{Name: "localhost", Port: port}, nil
}

// checkHostname accepts ASCII names of letters, digits and hyphens. An
// internationalized name is entered in its ASCII (xn--) form.
func checkHostname(name string) error {
	if strings.HasPrefix(name, "*") {
		return errors.New("wildcards aren't supported: add each host")
	}
	if len(name) > 253 {
		return errors.New("a host name has at most 253 characters")
	}
	// Browsers and resolvers read a name whose last label is a number, such
	// as 127.1 or 0x7f000001, as an IPv4 address.
	last := name[strings.LastIndexByte(name, '.')+1:]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") {
		return fmt.Errorf("write %q as a full address, such as 127.0.0.1", name)
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("%q is not a valid host name", name)
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				if r > 127 {
					return fmt.Errorf("enter %q in its ASCII form, starting with xn--", name)
				}
				return fmt.Errorf("%q is not a valid host name", name)
			}
		}
	}
	return nil
}

// String is the canonical entry: name, name:port, or [v6]:port.
func (h Host) String() string {
	if h.Port == 0 {
		return h.Name
	}
	return net.JoinHostPort(h.Name, strconv.Itoa(h.Port))
}

// Loopback reports an entry for an app on this machine.
func (h Host) Loopback() bool { return h.Name == "localhost" }

// Local reports an entry on this machine or its local network: a loopback or
// private address, a single-label name, or a special-use local name. Every
// other entry is public, and only matters under Limited access.
func (h Host) Local() bool {
	if h.Loopback() {
		return true
	}
	if addr, err := netip.ParseAddr(h.Name); err == nil {
		return addr.IsPrivate() || sharedAddressSpace.Contains(addr)
	}
	if !strings.Contains(h.Name, ".") {
		return true
	}
	for _, suffix := range localSuffixes {
		if strings.HasSuffix(h.Name, suffix) {
			return true
		}
	}
	return false
}

// Matches reports whether the entry allows host on port. An entry names one
// host, not its subdomains, and every port unless it names one.
func (h Host) Matches(host string, port int) bool {
	return requestName(host) == h.Name && (h.Port == 0 || h.Port == port)
}
