package policyguard

import (
	"bytes"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type Guard struct {
	networkPolicy       NetworkPolicy
	deniedNetworkRanges []netip.Prefix
}

func Load(networkPolicyPath string) (*Guard, error) {
	networkPolicy, err := loadNetworkPolicy(networkPolicyPath)
	if err != nil {
		return nil, err
	}
	return NewGuard(networkPolicy)
}

func NewGuard(networkPolicy NetworkPolicy) (*Guard, error) {
	if networkPolicy.Mode != "deny_by_default" {
		return nil, fmt.Errorf("network policy mode %q is unsupported", networkPolicy.Mode)
	}
	networkPolicy, ranges, err := normalizeNetworkPolicy(networkPolicy)
	if err != nil {
		return nil, err
	}
	return &Guard{networkPolicy: networkPolicy, deniedNetworkRanges: ranges}, nil
}

func loadNetworkPolicy(path string) (NetworkPolicy, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return NetworkPolicy{}, fmt.Errorf("read network policy %q: %w", path, err)
	}

	var policy NetworkPolicy
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&policy); err != nil {
		return NetworkPolicy{}, fmt.Errorf("decode network policy %q: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return NetworkPolicy{}, fmt.Errorf("network policy %q must contain one YAML document", path)
	}
	if policy.Version == "" || policy.PolicyID == "" {
		return NetworkPolicy{}, fmt.Errorf("network policy %q is missing required version/policy_id", path)
	}
	return policy, nil
}

func canonicalize(values []string) []string {
	if len(values) == 0 {
		return nil
	}

	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized := strings.TrimSpace(strings.ToLower(value))
		if normalized == "" {
			continue
		}
		set[normalized] = struct{}{}
	}

	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
