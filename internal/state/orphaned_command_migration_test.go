package state

import (
	"context"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

// A cancellation that waited for an operator to recover missing guardian
// evidence waits for quiescence again, which Kingdom's own proof now resumes.
func TestOrphanedCommandMigrationReturnsQuarantinedCancellationsToQuiescence(t *testing.T) {
	testutil.SkipSingleGoroutineUnderRace(t)
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	var before []dbmigrations.Migration
	for _, name := range names {
		if name >= "0010_orphaned_command_closure.up.sql" {
			break
		}
		raw, err := dbmigrations.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, dbmigrations.Migration{Name: name, SQL: raw})
	}
	if err := dbmigrations.Apply(ctx, db, before, at); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCanonicalRoles(ctx, db, at); err != nil {
		t.Fatal(err)
	}
	const now = "2026-12-10T12:00:00Z"
	statements := []string{
		`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work', 'Old', 'Test', '{}', '` + now + `')`,
		`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('workflow', 'test', 'v1', '{}', '` + now + `')`,
		`INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES ('run', NULL, 'work', 'workflow', 'running', 'approved', 1, '` + now + `', '` + now + `')`,
		`INSERT INTO agents (agent_id, role_id, status, spawn_depth, created_at, updated_at) VALUES ('agent', 'builder', 'idle', 0, '` + now + `', '` + now + `')`,
	}
	for i, state := range []string{"guardian_evidence_lost", "guardian_evidence_recovery_requested", "stop_retry_dispatched"} {
		id := string(rune('a' + i))
		statements = append(statements,
			`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version) VALUES ('node_`+id+`', 'run', 'implementation_`+id+`', 1, 1, 'blocked', 'builder', 'agent', 1)`,
			`INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, completion_mode, created_at, updated_at) VALUES ('attempt_`+id+`', 'run', 'node_`+id+`', 'committed_cancelled', 'server_response', '`+now+`', '`+now+`')`,
			`INSERT INTO attempt_cancel_outbox (cancel_outbox_id, attempt_id, run_id, node_run_id, requested_at, status, handoff_state, created_at, updated_at) VALUES ('cancel_`+id+`', 'attempt_`+id+`', 'run', 'node_`+id+`', '`+now+`', 'pending', '`+state+`', '`+now+`', '`+now+`')`,
		)
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow(`SELECT group_concat(cancel_outbox_id || ':' || handoff_state, ' ') FROM (SELECT * FROM attempt_cancel_outbox ORDER BY cancel_outbox_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "cancel_a:awaiting_quiescence cancel_b:awaiting_quiescence cancel_c:stop_retry_dispatched"; got != want {
		t.Fatalf("cancellations after the migration: %q, want %q", got, want)
	}
	if columnExists(t, db, "provider_process_guards", "quiescence_evidence_lost_at") {
		t.Fatal("the quarantine column is still there")
	}
	if _, err := db.Exec(`UPDATE attempt_cancel_outbox SET handoff_state = 'guardian_evidence_lost' WHERE cancel_outbox_id = 'cancel_c'`); err == nil {
		t.Fatal("a removed handoff state is still accepted")
	}
}
