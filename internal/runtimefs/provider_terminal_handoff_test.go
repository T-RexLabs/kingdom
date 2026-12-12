package runtimefs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/securefs"
	"kingdom/internal/testutil/testdb"
)

func TestProviderTerminalHandoffWireBound(t *testing.T) {
	t.Parallel()

	rootPath := t.TempDir()
	store, err := NewStore(testdb.Empty(t), rootPath)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	const invocationID = "invocation-handoff-wire-boundary"
	limit := int(ProviderTerminalHandoffWireLimit)
	wire := make([]byte, limit+1)
	identity, err := store.PersistProviderTerminalHandoff(invocationID, wire[:limit])
	if err != nil || identity.SizeBytes != int64(limit) {
		t.Fatalf("persist exact-limit handoff identity=%#v err=%v", identity, err)
	}
	file, found, err := store.ReadProviderTerminalHandoff(invocationID)
	if err != nil || !found || len(file.Wire) != limit || file.Identity.SizeBytes != int64(limit) {
		t.Fatalf("read exact-limit handoff bytes=%d identity=%#v found=%t err=%v", len(file.Wire), file.Identity, found, err)
	}

	path := providerTerminalHandoffTestPath(rootPath, invocationID)
	if err := os.Truncate(path, int64(limit+1)); err != nil {
		t.Fatalf("extend handoff past wire limit: %v", err)
	}
	overflow, found, err := store.ReadProviderTerminalHandoff(invocationID)
	if !found || !errors.Is(err, securefs.ErrLimitExceeded) || overflow.Identity.SizeBytes != int64(limit+1) {
		t.Fatalf("oversized handoff identity=%#v found=%t err=%v, want bounded read", overflow.Identity, found, err)
	}

	const overflowInvocationID = "invocation-handoff-persist-overflow"
	if _, err := store.PersistProviderTerminalHandoff(overflowInvocationID, wire); err == nil {
		t.Fatal("expected persist to reject a handoff one byte over the limit")
	}
	if _, found, err := store.ReadProviderTerminalHandoff(overflowInvocationID); err != nil || found {
		t.Fatalf("rejected handoff persisted file: found=%t err=%v", found, err)
	}
}

func providerTerminalHandoffTestPath(rootPath, invocationID string) string {
	sum := sha256.Sum256([]byte(invocationID))
	return filepath.Join(rootPath, "provider-completion", "handoffs", hex.EncodeToString(sum[:])+".json")
}
