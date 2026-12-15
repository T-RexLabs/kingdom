package state

import (
	"context"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

// Every terminal recovery marker set before Kingdom recorded its reason was set
// by a live worker that could not save the provider's answer, never by a stop.
func TestRestartRecoveryMigrationKeepsEarlierMarkersAsHandoffFailures(t *testing.T) {
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	var before []dbmigrations.Migration
	for _, name := range names {
		if name >= "0013_restart_recovery.up.sql" {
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
	const now = "2026-12-13T12:00:00Z"
	for _, statement := range []string{
		`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work', 'Old', 'Test', '{}', '` + now + `')`,
		`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('workflow', 'test', 'v1', '{}', '` + now + `')`,
		`INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES ('run', NULL, 'work', 'workflow', 'running', 'approved', 1, '` + now + `', '` + now + `')`,
		`INSERT INTO agents (agent_id, role_id, status, spawn_depth, created_at, updated_at) VALUES ('agent', 'builder', 'busy', 0, '` + now + `', '` + now + `')`,
		`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version) VALUES ('node', 'run', 'implementation', 1, 1, 'running', 'builder', 'agent', 1)`,
		`INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, completion_mode, created_at, updated_at) VALUES ('attempt', 'run', 'node', 'running', 'server_response', '` + now + `', '` + now + `')`,
		`INSERT INTO provider_invocations (provider_invocation_id, attempt_id, run_id, node_run_id, invocation_state, completion_mode, terminal_recovery_required_at, created_at, updated_at) VALUES ('marked', 'attempt', 'run', 'node', 'open', 'server_response', '` + now + `', '` + now + `', '` + now + `')`,
		`INSERT INTO provider_invocations (provider_invocation_id, attempt_id, run_id, node_run_id, invocation_state, completion_mode, created_at, updated_at) VALUES ('unmarked', 'attempt', 'run', 'node', 'superseded', 'server_response', '` + now + `', '` + now + `')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"marked": "handoff_failed", "unmarked": ""} {
		var reason string
		if err := db.QueryRow(`SELECT terminal_recovery_reason FROM provider_invocations WHERE provider_invocation_id = ?`, id).Scan(&reason); err != nil || reason != want {
			t.Fatalf("%s reason=%q err=%v, want %q", id, reason, err, want)
		}
	}
	if _, err := db.Exec(`UPDATE provider_invocations SET terminal_recovery_reason = 'unknown' WHERE provider_invocation_id = 'marked'`); err == nil {
		t.Fatal("an unknown recovery reason was accepted")
	}
}
