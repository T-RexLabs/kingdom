package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestTransactionCommitsWhenBodySucceeds(t *testing.T) {
	ctx := context.Background()
	db := openTestDatabase(t)
	if err := Transaction(ctx, db, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO items (value) VALUES ('kept')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := itemCount(t, db); n != 1 {
		t.Fatalf("items=%d, want 1", n)
	}
}

func TestTransactionRollsBackWhenBodyFails(t *testing.T) {
	ctx := context.Background()
	db := openTestDatabase(t)
	failure := errors.New("body failed")
	err := Transaction(ctx, db, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO items (value) VALUES ('dropped')`); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("err=%v, want the body's error", err)
	}
	if n := itemCount(t, db); n != 0 {
		t.Fatalf("items=%d, want 0", n)
	}
}

func itemCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM items`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
