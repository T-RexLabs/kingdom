package state

import (
	"strings"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

func TestWorkflowBackendOwnership(t *testing.T) {
	db := testdb.Empty(t)
	if err := dbmigrations.ApplyAll(t.Context(), db, time.Now()); err != nil {
		t.Fatal(err)
	}
	seedMinimumGraph(t, db)

	const insert = `INSERT INTO workflow_runs
		(run_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at, backend_engine)
		SELECT ?, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at, ?
		FROM workflow_runs WHERE run_id = 'run_1'`

	t.Run("accepts Rexy without changing the OpenCode default", func(t *testing.T) {
		if _, err := db.Exec(insert, "run_rexy", "rexy"); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]string{"run_1": "opencode", "run_rexy": "rexy"} {
			var got string
			if err := db.QueryRow(`SELECT backend_engine FROM workflow_runs WHERE run_id = ?`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("run %s backend = %q, want %q", id, got, want)
			}
		}
	})

	t.Run("rejects an unknown engine", func(t *testing.T) {
		if _, err := db.Exec(insert, "run_unknown", "unknown"); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Fatalf("insert run with unknown engine: %v", err)
		}
	})

	t.Run("rejects switching either persisted engine", func(t *testing.T) {
		for id, engine := range map[string]string{"run_1": "rexy", "run_rexy": "opencode"} {
			_, err := db.Exec(`UPDATE workflow_runs SET backend_engine = ? WHERE run_id = ?`, engine, id)
			if err == nil || !strings.Contains(err.Error(), "workflow run backend is immutable") {
				t.Fatalf("change backend of %s: %v", id, err)
			}
		}
	})
}
