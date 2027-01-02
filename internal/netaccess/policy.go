package netaccess

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Level is a run's Internet Access.
type Level string

const (
	// Off reaches nothing. Kingdom's own install step still reaches the
	// package registries.
	Off Level = "off"
	// Limited reaches the package registries and the Allowed Hosts.
	Limited Level = "limited"
	// Full reaches every public host and the Allowed Hosts.
	Full Level = "full"
)

// ParseLevel reads a stored level.
func ParseLevel(value string) (Level, error) {
	switch level := Level(value); level {
	case Off, Limited, Full:
		return level, nil
	}
	return "", fmt.Errorf("internet access %q is not off, limited or full", value)
}

// Registries are the package registries of the supported toolchains, which
// Limited reaches without an entry. Large Go module archives are served from
// storage.googleapis.com, which serves every public Cloud Storage bucket;
// Gradle plugin jars from plugins-artifacts.gradle.org.
var Registries = []string{
	"proxy.golang.org", "sum.golang.org", "storage.googleapis.com",
	"registry.npmjs.org",
	"pypi.org", "files.pythonhosted.org",
	"index.crates.io", "static.crates.io", "static.rust-lang.org",
	"repo.maven.apache.org", "plugins.gradle.org", "plugins-artifacts.gradle.org",
}

// Policy is what one command's or page's traffic may reach.
type Policy struct {
	Level   Level
	Allowed []Host
	// KingdomPorts are this Kingdom's own loopback ports, such as its API's,
	// which nothing an agent runs may reach, whatever the list says.
	KingdomPorts []int
}

// Decision is whether a host may be reached by name, before its addresses
// are checked.
type Decision struct {
	Allowed bool
	Reason  string
	// Entry is the Allowed Hosts entry that would allow a refused host, or
	// empty when no entry can, such as under Off or at Kingdom's own port.
	Entry string
	// Listed is a host on the Allowed Hosts, which alone may resolve to a
	// private network. PortListed is one whose entry names its port, which
	// alone may resolve to this machine: an entry without a port would open
	// every local port.
	Listed, PortListed bool
}

// Decide checks a requested host and port against the level and the list.
func (p Policy) Decide(host string, port int) Decision {
	host = RequestName(host)
	if host == "localhost" && slices.Contains(p.KingdomPorts, port) {
		return Decision{Reason: "it's Kingdom's own port"}
	}
	if p.Level == Off {
		return Decision{Reason: "this run's Internet Access is Off"}
	}
	// An entry that names the port wins over one that doesn't, since only it
	// may reach this machine.
	listed := Decision{}
	for _, entry := range p.Allowed {
		if entry.Matches(host, port) {
			listed = Decision{Allowed: true, Listed: true, PortListed: entry.Port != 0}
			if listed.PortListed {
				break
			}
		}
	}
	if listed.Allowed {
		return listed
	}
	switch {
	case host == "localhost":
		return Decision{Reason: "it's on this machine: add it to Allowed Hosts with its port", Entry: allowEntry(net.JoinHostPort(host, strconv.Itoa(port)))}
	case p.Level == Full:
		return Decision{Allowed: true}
	case slices.Contains(Registries, host):
		return Decision{Allowed: true}
	}
	return Decision{Reason: "it isn't in Allowed Hosts, and this run's Internet Access is Limited", Entry: allowEntry(host)}
}

// LoopbackPorts are the ports of the allowed apps on this machine, which a
// command's sandbox opens directly so any protocol works.
func (p Policy) LoopbackPorts() []int {
	if p.Level == Off {
		return nil
	}
	var ports []int
	for _, entry := range p.Allowed {
		if entry.Loopback() && !slices.Contains(p.KingdomPorts, entry.Port) && !slices.Contains(ports, entry.Port) {
			ports = append(ports, entry.Port)
		}
	}
	slices.Sort(ports)
	return ports
}

// allowEntry is candidate as Allowed Hosts stores it, or empty when Allowed
// Hosts would refuse it, so Kingdom never suggests an entry it can't keep.
func allowEntry(candidate string) string {
	host, err := ParseHost(candidate)
	if err != nil {
		return ""
	}
	return host.String()
}

// RequestName is a requested host as entries and visits name it: lower
// case, without a trailing dot, and localhost for every loopback address.
func RequestName(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.IsLoopback() {
			return "localhost"
		}
		return addr.String()
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "localhost"
	}
	return host
}

// Refusal is traffic Kingdom refused, said in words people and agents read,
// with the Allowed Hosts entry that would allow it, if any can.
type Refusal struct {
	Host   string
	Port   int
	Reason string
	Entry  string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("Kingdom refused %s: %s", net.JoinHostPort(r.Host, strconv.Itoa(r.Port)), r.Reason)
}

// ListenPort is the port of a listen address such as 127.0.0.1:8080, for
// KingdomPorts.
func ListenPort(address string) (int, error) {
	_, raw, err := net.SplitHostPort(address)
	if err != nil {
		return 0, fmt.Errorf("listen address %q: %w", address, err)
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("listen address %q has no valid port", address)
	}
	return port, nil
}
