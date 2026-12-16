package state

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
)

// applyMigrationsBefore applies every migration that sorts before name, so a
// test can seed the schema that migration starts from.
func applyMigrationsBefore(t *testing.T, ctx context.Context, db *sql.DB, name string, at time.Time) {
	t.Helper()
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	var before []dbmigrations.Migration
	for _, candidate := range names {
		if candidate >= name {
			break
		}
		raw, err := dbmigrations.Read(candidate)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, dbmigrations.Migration{Name: candidate, SQL: raw})
	}
	if err := dbmigrations.Apply(ctx, db, before, at); err != nil {
		t.Fatal(err)
	}
}
