package orchestration

import (
	"database/sql"
	"slices"
	"testing"

	"kingdom/internal/testutil/testdb"
)

// An agent is told its run's Internet Access, in words for its own tools, and
// the Allowed Hosts as they are when its step starts.
func TestRunInternetAccessComesFromTheRunAndAllowedHosts(t *testing.T) {
	db, err := sql.Open("sqlite", testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	seedSimpleDispatchRun(t, db)
	mustExec(t, db, `UPDATE workflow_runs SET internet_access='limited' WHERE run_id='run_dispatch'`)
	mustExec(t, db, `INSERT INTO allowed_hosts(host,created_at) VALUES('wiki.internal','2026-03-01T12:00:00Z'),('localhost:5432','2026-03-01T12:00:00Z')`)
	loop := &orchestrationLoop{db: db}
	builder, err := loop.runInternetAccess(t.Context(), "run_dispatch", "builder")
	if err != nil {
		t.Fatal(err)
	}
	if builder.Level != "limited" || !builder.Browser || !builder.Commands || !slices.Equal(builder.AllowedHosts, []string{"localhost:5432", "wiki.internal"}) {
		t.Fatalf("builder's access %+v", builder)
	}
	reviewer, err := loop.runInternetAccess(t.Context(), "run_dispatch", "reviewer")
	if err != nil || !reviewer.Browser || reviewer.Commands {
		t.Fatalf("reviewer's access %+v, %v", reviewer, err)
	}
	if _, err := loop.runInternetAccess(t.Context(), "run_unknown", "builder"); err == nil {
		t.Fatal("access for a run that doesn't exist")
	}
}
