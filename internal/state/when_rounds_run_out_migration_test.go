package state

import (
	"context"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

// A run that kept going until all gates approved keeps doing so; every other
// run passes and continues when its rounds run out.
func TestWhenRoundsRunOutMigrationKeepsUntilApprovedRuns(t *testing.T) {
	testutil.SkipSingleGoroutineUnderRace(t)
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	applyMigrationsBefore(t, ctx, db, "0015_when_rounds_run_out.up.sql", at)
	if err := EnsureCanonicalRoles(ctx, db, at); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work', 'Work', 'Text', '{}', '2026-12-16T12:00:00Z')`,
		`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('definition', 'work-order-v1', 'seed-v1', '{}', '2026-12-16T12:00:00Z')`,
		`INSERT INTO workflow_runs (run_id, work_order_id, workflow_definition_id, run_status, plan_state, run_until_all_approve, created_at, updated_at) VALUES ('until-approved', 'work', 'definition', 'succeeded', 'approved', 1, '2026-12-16T12:00:00Z', '2026-12-16T12:00:00Z')`,
		`INSERT INTO workflow_runs (run_id, work_order_id, workflow_definition_id, run_status, plan_state, run_until_all_approve, created_at, updated_at) VALUES ('capped', 'work', 'definition', 'succeeded', 'approved', 0, '2026-12-16T12:00:00Z', '2026-12-16T12:00:00Z')`,
		`INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('review-node', 'definition', 'execution_review', 'reviewer', 'execution_review', '2026-12-16T12:00:00Z')`,
		`INSERT INTO workflow_runs (run_id, work_order_id, workflow_definition_id, run_status, plan_state, max_execution_review_cycles, max_validation_rework_cycles, created_at, updated_at) VALUES ('zero-running', 'work', 'definition', 'running', 'approved', 0, 0, '2026-12-16T12:00:00Z', '2026-12-16T12:00:00Z')`,
		`INSERT INTO workflow_runs (run_id, work_order_id, workflow_definition_id, run_status, plan_state, max_execution_review_cycles, created_at, updated_at) VALUES ('zero-finished', 'work', 'definition', 'succeeded', 'approved', 0, '2026-12-16T12:00:00Z', '2026-12-16T12:00:00Z')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"until-approved": "keep_going", "capped": "pass_and_continue"}
	for runID, choice := range want {
		var got string
		if err := db.QueryRowContext(ctx, `SELECT when_rounds_run_out FROM workflow_runs WHERE run_id = ?`, runID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != choice {
			t.Errorf("run %s: when_rounds_run_out = %q, want %q", runID, got, choice)
		}
	}
	// A limit of 0 used to pass a gate without running it. A run in progress
	// gets 1 round for each gate it has; a finished run keeps its history.
	for runID, want := range map[string][2]int{"zero-running": {1, 0}, "zero-finished": {0, 0}} {
		var review, validation int
		if err := db.QueryRowContext(ctx, `SELECT max_execution_review_cycles, max_validation_rework_cycles FROM workflow_runs WHERE run_id = ?`, runID).Scan(&review, &validation); err != nil {
			t.Fatal(err)
		}
		if review != want[0] || validation != want[1] {
			t.Errorf("run %s: limits = %d/%d, want %d/%d", runID, review, validation, want[0], want[1])
		}
	}
	if _, err := db.ExecContext(ctx, `SELECT run_until_all_approve FROM workflow_runs`); err == nil {
		t.Fatal("run_until_all_approve must be dropped")
	}
}
