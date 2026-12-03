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
				PlatformNodeClassOverrides: map[string]map[string][]string{
					"darwin": {workflow.NodeClassDelegatedExecution: {"platform.example", "denied.example"}},
					"linux":  {workflow.NodeClassDelegatedExecution: {"other-platform.example"}},
				},
			},
			"qa-validator": {DefaultAllowedDomains: []string{"other-role.example"}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	guard.networkPlatform = "darwin"
	scope := guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution)
	want := []string{"default.example", "platform.example", "registry.example"}
	if !slices.Equal(scope.AllowedDomains, want) {
		t.Fatalf("allowed domains: got %q, want %q", scope.AllowedDomains, want)
	}
	if !scope.AllowsDomain("Registry.Example.") {
		t.Fatal("normalized allowed hostname was refused")
	}
	for _, host := range []string{"denied.example", "other-node.example", "other-role.example", "other-platform.example", "nested.registry.example", "registry.example.evil", "127.0.0.1"} {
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

func TestNetworkPolicyRejectsNoncanonicalNodeClasses(t *testing.T) {
	rolePath, _ := policyPaths(t)
	for _, test := range []struct{ key, override, suggestion string }{
		{"build", "node_class_overrides:\n      build: [proxy.golang.org]", workflow.NodeClassDelegatedExecution},
		{"dependency_install", "node_class_overrides:\n      dependency_install: [proxy.golang.org]", workflow.NodeClassDelegatedExecution},
		{"delegated_executon", "node_class_overrides:\n      delegated_executon: [proxy.golang.org]", workflow.NodeClassDelegatedExecution},
		{"validation_gate", "platform_node_class_overrides:\n      linux:\n        validation_gate: [proxy.golang.org]", workflow.NodeClassValidationGates},
		{"macos", "platform_node_class_overrides:\n      macos:\n        delegated_execution: [proxy.golang.org]", "darwin"},
	} {
		t.Run(test.key, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "network_policy.yaml")
			policy := "version: v1\npolicy_id: test\nmode: deny_by_default\nroles:\n  builder:\n    " + test.override + "\n"
			if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadFromFiles(rolePath, path, nil)
			if err == nil || !strings.Contains(err.Error(), test.key) || !strings.Contains(err.Error(), test.suggestion) {
				t.Fatalf("expected an actionable network node class error, got %v", err)
			}
		})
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

func TestShippedNetworkPoliciesScopeRegistriesByPlatform(t *testing.T) {
	rolePath, sourcePath := policyPaths(t)
	embeddedPath := filepath.Join(filepath.Dir(filepath.Dir(sourcePath)), "internal", "bootstrapassets", "files", "policies", "network_policy.yaml")
	for _, path := range []string{sourcePath, embeddedPath} {
		t.Run(path, func(t *testing.T) {
			guard, err := LoadFromFiles(rolePath, path, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, platform := range []string{"linux", "windows", "darwin"} {
				guard.networkPlatform = platform
				for role, class := range map[string]string{
					"builder":              workflow.NodeClassDelegatedExecution,
					"reviewer":             workflow.NodeClassExecutionReview,
					"qa-validator":         workflow.NodeClassValidationGates,
					"security-validator":   workflow.NodeClassValidationGates,
					"resilience-validator": workflow.NodeClassValidationGates,
				} {
					scope := guard.NetworkScope(role, class)
					if platform == "darwin" && len(scope.AllowedDomains) != 0 {
						t.Errorf("stock Darwin %s grants = %q, want offline", role, scope.AllowedDomains)
					}
					if platform != "darwin" && !scope.AllowsDomain("proxy.golang.org") {
						t.Errorf("stock %s %s lacks the module proxy: %q", platform, role, scope.AllowedDomains)
					}
				}
			}
		})
	}
}
