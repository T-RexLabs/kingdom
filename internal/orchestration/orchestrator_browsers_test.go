package orchestration

import (
	"testing"
	"time"

	"kingdom/internal/testutil/testdb"
)

// A browser tab belongs to an attempt while it is queued, starting or
// running; an attempt that ended, or that the database never had, has none.
func TestBrowserRunsTellWhetherAnAttemptIsAtWork(t *testing.T) {
	db := testdb.Open(t)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	for _, row := range []struct {
		statement string
		args      []any
	}{
		{`INSERT INTO roles(role_id,display_name,can_spawn,created_at) VALUES('role','Role',0,?)`, []any{stamp}},
		{`INSERT INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent','role','busy',0,?,?)`, []any{stamp, stamp}},
		{`INSERT INTO work_orders(work_order_id,work_order_title,work_order_text,metadata_json,created_at) VALUES('work','Work','Work','{}',?)`, []any{stamp}},
		{`INSERT INTO workflow_definitions(workflow_definition_id,workflow_name,workflow_version,definition_json,created_at) VALUES('workflow','workflow','1','{}',?)`, []any{stamp}},
		{`INSERT INTO workflow_runs(run_id,work_order_id,workflow_definition_id,run_status,plan_state,created_at,updated_at) VALUES('run','work','workflow','running','approved',?,?)`, []any{stamp, stamp}},
	} {
		if _, err := db.Exec(row.statement, row.args...); err != nil {
			t.Fatal(err)
		}
	}
	for i, state := range []string{"queued", "starting", "running", "terminal_observed", "committed_success", "committed_failure", "committed_cancelled"} {
		node := "node-" + state
		if _, err := db.Exec(`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES(?,'run',?,1,1,'running','role','agent')`, node, "build-"+state); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,created_at,updated_at) VALUES(?,'run',?,?,'server_response',?,?)`, "attempt-"+state, node, state, stamp, stamp); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	runs := browserRuns{o: &orchestrationLoop{db: db}}
	for state, want := range map[string]bool{"queued": true, "starting": true, "running": true, "terminal_observed": false, "committed_success": false, "committed_failure": false, "committed_cancelled": false, "missing": false} {
		active, err := runs.AttemptActive(t.Context(), "attempt-"+state)
		if err != nil || active != want {
			t.Fatalf("attempt %s: active %t, %v; want %t", state, active, err, want)
		}
	}
}
