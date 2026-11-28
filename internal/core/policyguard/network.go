package policyguard

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"kingdom/internal/core/workflow"
)

const originalNetworkPolicySHA256 = "ae7b71195c20413fc9271e1d4aaad6d854c8af72c21fb0e09caf2f1ac5c41ecb"

// The old shipped file named Build and dependency installation rather than
// the canonical workflow node classes. Update only an untouched copy in
// memory so every operator-edited rule remains exactly as configured.
func applyOriginalNetworkPolicyDefaults(raw []byte, policy NetworkPolicy) {
	lf := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	if fmt.Sprintf("%x", sha256.Sum256(lf)) != originalNetworkPolicySHA256 {
		return
	}
	for role, nodeClass := range map[string]string{
		"builder":              workflow.NodeClassDelegatedExecution,
		"reviewer":             workflow.NodeClassExecutionReview,
		"qa-validator":         workflow.NodeClassValidationGates,
		"security-validator":   workflow.NodeClassValidationGates,
		"resilience-validator": workflow.NodeClassValidationGates,
	} {
		rules := policy.Roles[role].NodeClassOverrides
		rules[nodeClass] = rules["build"]
	}
}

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
	domains := slices.Concat(rules.DefaultAllowedDomains, rules.NodeClassOverrides[nodeClass])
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
		overrides := make(map[string][]string, len(rules.NodeClassOverrides))
		for nodeClass, domains := range rules.NodeClassOverrides {
			allowed, err := normalizeAllowedDomains(domains)
			if err != nil {
				return NetworkPolicy{}, nil, fmt.Errorf("network policy role %q node class %q: %w", roleID, nodeClass, err)
			}
			overrides[nodeClass] = allowed
		}
		roles[roleID] = NetworkRoleRule{DefaultAllowedDomains: defaults, NodeClassOverrides: overrides}
	}
	policy.Roles = roles
	return policy, ranges, nil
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
