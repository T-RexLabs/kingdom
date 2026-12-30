package sqlitex

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn, err := DSN(filepath.Join(t.TempDir(), "kingdom.db"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func countItems(ctx context.Context, t *testing.T, tx *sql.Tx) {
	t.Helper()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM items`).Scan(&n); err != nil {
		t.Fatal(err)
	}
}

// A transaction that reads and then writes must not fail because another
// connection wrote in between (SQLITE_BUSY_SNAPSHOT for a deferred one).
func TestWriteTransactionIsNotInvalidatedByAnotherWrite(t *testing.T) {
	ctx := context.Background()
	db := openTestDatabase(t)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	countItems(ctx, t, tx)

	other := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(ctx, `INSERT INTO items (value) VALUES ('other')`)
		other <- err
	}()
	select {
	case err := <-other:
		t.Fatalf("another connection wrote inside an open write transaction: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO items (value) VALUES ('mine')`); err != nil {
		t.Fatalf("write after read: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := <-other; err != nil {
		t.Fatalf("the other write did not wait for the transaction: %v", err)
	}
}

// A transaction that reads and then writes waits for a writer that holds the
// lock, instead of failing at once with SQLITE_BUSY.
func TestWriteTransactionWaitsForTheWriteLock(t *testing.T) {
	ctx := context.Background()
	db := openTestDatabase(t)

	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, `INSERT INTO items (value) VALUES ('holder')`); err != nil {
		t.Fatal(err)
	}
	const hold = 300 * time.Millisecond
	released := make(chan error, 1)
	go func() {
		time.Sleep(hold)
		released <- holder.Commit()
	}()

	started := time.Now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin while another writer holds the lock: %v", err)
	}
	defer tx.Rollback()
	countItems(ctx, t, tx)
	if _, err := tx.ExecContext(ctx, `INSERT INTO items (value) VALUES ('mine')`); err != nil {
		t.Fatalf("write after read while another writer held the lock: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if waited := time.Since(started); waited < hold/2 {
		t.Fatalf("transaction finished after %v without waiting for the writer", waited)
	}
	if err := <-released; err != nil {
		t.Fatal(err)
	}
}

// Read-only transactions stay deferred: they read while a writer holds the
// lock, without waiting for it.
func TestReadOnlyTransactionDoesNotWaitForAWriter(t *testing.T) {
	ctx := context.Background()
	db := openTestDatabase(t)

	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := holder.ExecContext(ctx, `INSERT INTO items (value) VALUES ('holder')`); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only while a writer holds the lock: %v", err)
	}
	defer tx.Rollback()
	countItems(ctx, t, tx)
	if waited := time.Since(started); waited > time.Second {
		t.Fatalf("read-only transaction waited %v for a writer", waited)
	}
}

func TestDSNAppliesConnectionPragmas(t *testing.T) {
	dsn, err := DSN(filepath.Join(t.TempDir(), "kingdom.db"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	connections := make([]*sql.Conn, 0, 2)
	defer func() {
		for _, connection := range connections {
			_ = connection.Close()
		}
	}()
	for index := 0; index < 2; index++ {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		connections = append(connections, conn)
		var busyTimeout, foreignKeys, synchronous int
		if err := conn.QueryRowContext(t.Context(), `PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRowContext(t.Context(), `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRowContext(t.Context(), `PRAGMA synchronous`).Scan(&synchronous); err != nil {
			t.Fatal(err)
		}
		if busyTimeout != 5000 || foreignKeys != 1 || synchronous != 1 {
			t.Fatalf("connection %d pragmas: busy_timeout=%d foreign_keys=%d synchronous=%d", index+1, busyTimeout, foreignKeys, synchronous)
		}
	}
}

func TestDSNAcceptsRelativePath(t *testing.T) {
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relativePath, err := filepath.Rel(workingDirectory, filepath.Join(t.TempDir(), "kingdom.db"))
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := DSN(relativePath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		t.Fatalf("open relative sqlite path through %q: %v", dsn, err)
	}
}
