package policyguard

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"kingdom/internal/core/workflow"
)

// NetworkScope supplies the outbound limits for one role and node class.
// No hostname is reachable when the allowlist is empty.
type NetworkScope struct {
	AllowedDomains []string
	DeniedCIDRs    []netip.Prefix
}

func (s NetworkScope) AllowsDomain(host string) bool {
	return slices.Contains(s.AllowedDomains, normalizeNetworkHost(host))
}

func (g *Guard) NetworkScope(roleID, nodeClass string) NetworkScope {
	scope := NetworkScope{DeniedCIDRs: slices.Clone(g.deniedNetworkRanges)}
	rules := g.networkPolicy.Roles[roleID]
	domains := slices.Concat(rules.DefaultAllowedDomains, rules.NodeClassOverrides[nodeClass], rules.PlatformNodeClassOverrides[g.networkPlatform][nodeClass])
	slices.Sort(domains)
	for _, domain := range slices.Compact(domains) {
		if !slices.Contains(g.networkPolicy.GlobalDenies.Hostnames, domain) {
			scope.AllowedDomains = append(scope.AllowedDomains, domain)
		}
	}
	return scope
}

func normalizeNetworkPolicy(policy NetworkPolicy) (NetworkPolicy, []netip.Prefix, error) {
	var ranges []netip.Prefix
	for _, cidr := range canonicalize(policy.GlobalDenies.CIDRBlocks) {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			return NetworkPolicy{}, nil, fmt.Errorf("invalid globally denied network CIDR %q: %w", cidr, err)
		}
		if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		if prefix = prefix.Masked(); !slices.Contains(ranges, prefix) {
			ranges = append(ranges, prefix)
		}
	}
	var deniedHosts []string
	for _, host := range policy.GlobalDenies.Hostnames {
		name := normalizeNetworkHost(host)
		if address, err := netip.ParseAddr(name); err == nil {
			// Treat literal address entries as exact dial-time denials too.
			address = address.Unmap().WithZone("")
			prefix := netip.PrefixFrom(address, address.BitLen())
			if !slices.Contains(ranges, prefix) {
				ranges = append(ranges, prefix)
			}
		} else if !validNetworkHostname(name) {
			return NetworkPolicy{}, nil, fmt.Errorf("invalid globally denied network hostname %q", host)
		}
		deniedHosts = append(deniedHosts, name)
	}
	policy.GlobalDenies.Hostnames = canonicalize(deniedHosts)
	roles := make(map[string]NetworkRoleRule, len(policy.Roles))
	for roleID, rules := range policy.Roles {
		defaults, err := normalizeAllowedDomains(rules.DefaultAllowedDomains)
		if err != nil {
			return NetworkPolicy{}, nil, fmt.Errorf("network policy role %q: %w", roleID, err)
		}
		overrides, err := normalizeNodeClassOverrides(rules.NodeClassOverrides)
		if err != nil {
			return NetworkPolicy{}, nil, fmt.Errorf("network policy role %q node_class_overrides: %w", roleID, err)
		}
		platformOverrides := make(map[string]map[string][]string, len(rules.PlatformNodeClassOverrides))
		for platform, classes := range rules.PlatformNodeClassOverrides {
			if platform != "linux" && platform != "windows" && platform != "darwin" {
				return NetworkPolicy{}, nil, fmt.Errorf("network policy role %q has unsupported platform_node_class_overrides key %q; use linux, windows, or darwin", roleID, platform)
			}
			normalized, err := normalizeNodeClassOverrides(classes)
			if err != nil {
				return NetworkPolicy{}, nil, fmt.Errorf("network policy role %q platform_node_class_overrides %q: %w", roleID, platform, err)
			}
			platformOverrides[platform] = normalized
		}
		roles[roleID] = NetworkRoleRule{
			DefaultAllowedDomains: defaults, NodeClassOverrides: overrides, PlatformNodeClassOverrides: platformOverrides,
		}
	}
	policy.Roles = roles
	return policy, ranges, nil
}

func normalizeNodeClassOverrides(overrides map[string][]string) (map[string][]string, error) {
	normalized := make(map[string][]string, len(overrides))
	for nodeClass, domains := range overrides {
		if !workflow.IsCanonicalNodeClass(nodeClass) {
			return nil, fmt.Errorf("unsupported node class %q; replace it with a canonical workflow node class (%s)", nodeClass, strings.Join(workflow.CanonicalNodeClasses(), ", "))
		}
		allowed, err := normalizeAllowedDomains(domains)
		if err != nil {
			return nil, fmt.Errorf("node class %q: %w", nodeClass, err)
		}
		normalized[nodeClass] = allowed
	}
	return normalized, nil
}

func normalizeAllowedDomains(domains []string) ([]string, error) {
	var normalized []string
	for _, domain := range domains {
		host := normalizeNetworkHost(domain)
		lastDot := strings.LastIndexByte(host, '.')
		if lastDot < 0 || !validNetworkHostname(host) || strings.Trim(host[lastDot+1:], "0123456789") == "" {
			return nil, fmt.Errorf("invalid allowed network hostname %q", domain)
		}
		normalized = append(normalized, host)
	}
	return canonicalize(normalized), nil
}

func normalizeNetworkHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func validNetworkHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if char != '-' && (char < 'a' || char > 'z') && (char < '0' || char > '9') {
				return false
			}
		}
	}
	return true
}
