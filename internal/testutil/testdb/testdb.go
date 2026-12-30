// Package testdb gives each test its own SQLite database with the canonical schema.
//
// Applying every migration to a fresh database is the bulk of a database test's time, more so under -race, which
// instruments the whole (Go-translated) SQLite engine. So the schema is built once per test binary and each test gets
// a copy of it as a file. A file rather than :memory: because database/sql replaces a connection that a cancelled
// query left interrupted, and a new in-memory connection would open an empty database.
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/sqlitex"

	_ "modernc.org/sqlite"
)

var schemaImage = sync.OnceValues(buildSchema)

// Open returns a database holding every canonical migration, with foreign keys on, closed when the test ends.
func Open(t testing.TB) *sql.DB {
	t.Helper()
	return openDSN(t, DSN(t))
}

// Empty returns a database with no schema, with foreign keys on, closed when the test ends: for a test that builds its
// own tables or applies migrations itself.
func Empty(t testing.TB) *sql.DB {
	t.Helper()
	return openDSN(t, dsn(filepath.Join(t.TempDir(), "empty.db")))
}

func openDSN(t testing.TB, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// DSN writes a database holding every canonical migration into the test's temporary directory and returns a data
// source name for it with foreign keys on, for a test that opens it its own way: its own pool, a driver connector, or
// more pragmas appended as "&_pragma=...".
func DSN(t testing.TB) string {
	t.Helper()

	image, err := schemaImage()
	if err != nil {
		t.Fatalf("build test schema: %v", err)
	}
	path := filepath.Join(t.TempDir(), "kingdom.db")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatalf("write test database: %v", err)
	}
	return dsn(path)
}

// RuntimeDSN writes a database holding every canonical migration into the test's temporary directory and returns a
// data source name for it with the connection settings Kingdom itself uses, for a test of concurrent connections.
func RuntimeDSN(t testing.TB) string {
	t.Helper()

	image, err := schemaImage()
	if err != nil {
		t.Fatalf("build test schema: %v", err)
	}
	path := filepath.Join(t.TempDir(), "kingdom.db")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatalf("write test database: %v", err)
	}
	dsn, err := sqlitex.DSN(path)
	if err != nil {
		t.Fatalf("build runtime data source name: %v", err)
	}
	return dsn
}

// buildSchema migrates a scratch database the way runtime bootstrap does and returns its file image.
func buildSchema() ([]byte, error) {
	dir, err := os.MkdirTemp("", "kingdom-testdb-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	scratch, err := sql.Open("sqlite", dsn(filepath.Join(dir, "scratch.db")))
	if err != nil {
		return nil, err
	}
	defer scratch.Close()

	if err := dbmigrations.ApplyAll(context.Background(), scratch, time.Now().UTC()); err != nil {
		return nil, err
	}
	// The migration starts the idempotency retention clock at the time it runs. This image is used later, by tests
	// whose server clocks may be pinned anywhere, so each test's own clock starts it instead.
	if _, err := scratch.Exec(`UPDATE idempotency_retention_clock SET high_water_unix = 0`); err != nil {
		return nil, fmt.Errorf("reset idempotency retention clock: %w", err)
	}

	image := filepath.Join(dir, "schema.db")
	if _, err := scratch.Exec(`VACUUM INTO ?`, image); err != nil {
		return nil, fmt.Errorf("write schema image: %w", err)
	}
	return os.ReadFile(image)
}

func dsn(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // a Windows volume: file:///C:/...
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)"}).String()
}
