package sqlitex

import (
	"path/filepath"
	"testing"
)

// A service's pool is bounded, so its writers queue in the pool rather than
// each holding a connection while it waits for the write lock.
func TestOpenBoundsThePool(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "kingdom.db"), ServicePool)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	if got := db.Stats().MaxOpenConnections; got != ServicePool {
		t.Fatalf("pool allows %d connections, want %d", got, ServicePool)
	}
}

func TestOpenRequiresAPath(t *testing.T) {
	if _, err := Open(" ", 1); err == nil {
		t.Fatal("opened a database without a path")
	}
}
