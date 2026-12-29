package orchestration

import (
	"testing"
	"time"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/testutil/testdb"
)

// A browser tab belongs to an attempt while it is queued, starting or
// running, and to a planner turn while it is queued or running; one that
// ended, or that the database never had, has none.
func TestBrowserOwnersTellWhetherTheyAreAtWork(t *testing.T) {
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
	// A planning session has at most one turn at work, so each turn has its
	// own session.
	for _, state := range []string{"queued", "running", "succeeded", "failed", "cancelled"} {
		if _, err := db.Exec(`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES(?,'Plan','custom','active','ready','/project','{}',?,?)`, "session-"+state, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,created_at) VALUES(?,?,?,'reply',?,'{}',?)`, "turn-"+state, "acp-"+state, "session-"+state, state, stamp); err != nil {
			t.Fatalf("turn %s: %v", state, err)
		}
	}
	owners := browserOwners{db: db}
	for state, want := range map[string]bool{"queued": true, "starting": true, "running": true, "terminal_observed": false, "committed_success": false, "committed_failure": false, "committed_cancelled": false, "missing": false} {
		active, err := owners.Active(t.Context(), agentbrowser.Owner{Kind: agentbrowser.OwnerAttempt, ID: "attempt-" + state})
		if err != nil || active != want {
			t.Fatalf("attempt %s: active %t, %v; want %t", state, active, err, want)
		}
	}
	for state, want := range map[string]bool{"queued": true, "running": true, "succeeded": false, "failed": false, "cancelled": false, "missing": false} {
		active, err := owners.Active(t.Context(), agentbrowser.Owner{Kind: agentbrowser.OwnerPlanner, ID: "turn-" + state})
		if err != nil || active != want {
			t.Fatalf("planner turn %s: active %t, %v; want %t", state, active, err, want)
		}
	}
}
