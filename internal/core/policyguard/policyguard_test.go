package policyguard

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestNewGuardRequiresDenyByDefault(t *testing.T) {
	t.Parallel()

	if _, err := NewGuard(NetworkPolicy{Mode: "allow_by_default"}); err == nil {
		t.Fatal("expected network policy mode validation error")
	}
	if _, err := NewGuard(NetworkPolicy{Mode: "deny_by_default"}); err != nil {
		t.Fatalf("deny_by_default policy: %v", err)
	}
}

// shippedNetworkPolicy is the network policy kd init writes.
func shippedNetworkPolicy(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "policies", "network_policy.yaml")
}
