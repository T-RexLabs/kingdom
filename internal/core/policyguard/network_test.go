package policyguard

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kingdom/internal/core/workflow"
)

func TestNetworkScopeMergesOneRoleAndClassWithGlobalDenies(t *testing.T) {
	guard, err := NewGuard(RolePolicy{Mode: "deny_by_default", ForbiddenCommandClasses: []string{"git_destructive"}}, NetworkPolicy{
		Mode: "deny_by_default",
		GlobalDenies: NetworkGlobalDenies{
			Hostnames:  []string{"DENIED.example."},
			CIDRBlocks: []string{"203.0.113.33/24", "::ffff:198.51.100.0/120", "2001:db8::/32"},
		},
		Roles: map[string]NetworkRoleRule{
			"builder": {
				DefaultAllowedDomains: []string{"default.EXAMPLE", "denied.example"},
				NodeClassOverrides: map[string][]string{
					workflow.NodeClassDelegatedExecution: {"REGISTRY.example.", "default.example"},
					workflow.NodeClassValidationGates:    {"other-node.example"},
				},
			},
			"qa-validator": {DefaultAllowedDomains: []string{"other-role.example"}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution)
	want := []string{"default.example", "registry.example"}
	if !slices.Equal(scope.AllowedDomains, want) {
		t.Fatalf("allowed domains: got %q, want %q", scope.AllowedDomains, want)
	}
	if !scope.AllowsDomain("Registry.Example.") {
		t.Fatal("normalized allowed hostname was refused")
	}
	for _, host := range []string{"denied.example", "other-node.example", "other-role.example", "nested.registry.example", "registry.example.evil", "127.0.0.1"} {
		if scope.AllowsDomain(host) {
			t.Errorf("unexpectedly allowed %q", host)
		}
	}
	if domains := guard.NetworkScope("unrecognized", workflow.NodeClassDelegatedExecution).AllowedDomains; len(domains) != 0 {
		t.Fatalf("unknown role was granted destinations: %q", domains)
	}

	wantRanges := []netip.Prefix{netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("198.51.100.0/24")}
	if !slices.Equal(scope.DeniedCIDRs, wantRanges) {
		t.Fatalf("denied CIDRs: got %v, want %v", scope.DeniedCIDRs, wantRanges)
	}
	scope.DeniedCIDRs[0] = netip.MustParsePrefix("0.0.0.0/0")
	if !slices.Equal(guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution).DeniedCIDRs, wantRanges) {
		t.Fatal("a caller mutated the guard's network policy")
	}
}

func TestNetworkPolicyRejectsMisspelledFields(t *testing.T) {
	rolePath, _ := policyPaths(t)
	path := filepath.Join(t.TempDir(), "network_policy.yaml")
	policy := "version: v1\npolicy_id: test\nmode: deny_by_default\nglobal_denies:\n  cidr_block: [10.0.0.0/8]\n"
	if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromFiles(rolePath, path, nil); err == nil || !strings.Contains(err.Error(), "cidr_block") {
		t.Fatalf("unexpected load error: %v", err)
	}
}

func TestNetworkScopeDeniesLiteralHostnameEntriesAsAddresses(t *testing.T) {
	guard, err := NewGuard(RolePolicy{Mode: "deny_by_default", ForbiddenCommandClasses: []string{"git_destructive"}}, NetworkPolicy{
		Mode: "deny_by_default",
		GlobalDenies: NetworkGlobalDenies{
			Hostnames:  []string{"8.8.4.4", "::ffff:8.8.4.4", "2606:4700:4700::1111"},
			CIDRBlocks: []string{"8.8.4.4/32"},
		},
		Roles: map[string]NetworkRoleRule{"builder": {DefaultAllowedDomains: []string{"registry.example"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution)
	want := []netip.Prefix{netip.MustParsePrefix("8.8.4.4/32"), netip.MustParsePrefix("2606:4700:4700::1111/128")}
	if !scope.AllowsDomain("registry.example") || !slices.Equal(scope.DeniedCIDRs, want) {
		t.Fatalf("approved names or dial-time denied addresses were not preserved: %+v", scope)
	}
}

func TestNetworkPolicyRejectsMalformedDestinations(t *testing.T) {
	role := RolePolicy{Mode: "deny_by_default", ForbiddenCommandClasses: []string{"git_destructive"}}
	for _, host := range []string{"*.example.com", "https://example.com", "example.com:443", "localhost", "127.0.0.1", "example..com"} {
		network := NetworkPolicy{Mode: "deny_by_default", Roles: map[string]NetworkRoleRule{"builder": {DefaultAllowedDomains: []string{host}}}}
		if _, err := NewGuard(role, network, nil); err == nil {
			t.Errorf("invalid allowed hostname %q was accepted", host)
		}
	}
	network := NetworkPolicy{Mode: "deny_by_default", GlobalDenies: NetworkGlobalDenies{CIDRBlocks: []string{"10.0.0.0/44"}}}
	if _, err := NewGuard(role, network, nil); err == nil {
		t.Fatal("invalid denied CIDR was accepted")
	}
}

func TestOnlyUntouchedOriginalNetworkPolicyReceivesNewNodeDefaults(t *testing.T) {
	rolePath, networkPath := policyPaths(t)
	raw, err := os.ReadFile(networkPath)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join("testdata", "network-policy-original.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	previous := strings.ReplaceAll(string(original), "\r\n", "\n")
	for _, test := range []struct {
		name    string
		content string
		allowed bool
	}{
		{name: "current seed", content: string(raw), allowed: true},
		{name: "original seed", content: previous, allowed: true},
		{name: "original Windows seed", content: strings.ReplaceAll(previous, "\n", "\r\n"), allowed: true},
		{name: "operator-edited original", content: previous + "\n# operator configuration\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "network_policy.yaml")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			guard, err := LoadFromFiles(rolePath, path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution).AllowsDomain("proxy.golang.org"); got != test.allowed {
				t.Fatalf("default domain allowed = %t, want %t", got, test.allowed)
			}
			if after, err := os.ReadFile(path); err != nil || string(after) != test.content {
				t.Fatalf("loaded configuration was rewritten: %v", err)
			}
		})
	}
}
