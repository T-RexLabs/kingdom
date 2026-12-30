// Package sqlitex holds Kingdom's SQLite connection settings and its
// transaction helper.
package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Transaction runs body in one write transaction: it commits when body
// succeeds and rolls back otherwise.
func Transaction(ctx context.Context, db *sql.DB, body func(context.Context, *sql.Tx) error) error {
	if db == nil {
		return errors.New("database is required")
	}
	if body == nil {
		return errors.New("transaction body is required")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := body(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}
