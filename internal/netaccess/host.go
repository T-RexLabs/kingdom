// Package netaccess decides which hosts agents' network traffic may reach.
package netaccess

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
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
// reachable, whatever the list says.
var cloudMetadataHosts = map[string]bool{"metadata.google.internal": true, "metadata": true}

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
	if addr, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")); err == nil {
		return addressHost(addr.Unmap(), port)
	}
	name = strings.TrimSuffix(name, ".")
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
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("%q is not a port: use a number from 1 to 65535", rawPort)
	}
	return host, port, nil
}

func addressHost(addr netip.Addr, port int) (Host, error) {
	switch {
	case addr.IsLoopback():
		return loopbackHost(port)
	case addr.IsUnspecified():
		return Host{}, errors.New("an unspecified address names no host")
	case addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast():
		return Host{}, errors.New("link-local addresses, where cloud metadata services live, can never be allowed")
	case addr.IsMulticast():
		return Host{}, errors.New("a multicast address names no host")
	}
	return Host{Name: addr.String(), Port: port}, nil
}

func loopbackHost(port int) (Host, error) {
	if port == 0 {
		return Host{}, errors.New("add the port your local app listens on, such as localhost:3000")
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
		return addr.IsPrivate()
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
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		host = addr.Unmap().String()
	}
	return host == h.Name && (h.Port == 0 || h.Port == port)
}
