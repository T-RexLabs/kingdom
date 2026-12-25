package state

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

func seedLegacyPlanningSession(t *testing.T, db *sql.DB, id, title, at string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO planning_sessions (planning_session_id, title, title_state, lifecycle_state, conversation_state, project_root, model_selection_json, created_at, updated_at)
		VALUES (?, ?, 'custom', 'active', 'ready', '/workspace', '{}', ?, ?)`, id, title, at, at)
	if err != nil {
		t.Fatalf("seed legacy planning session %s: %v", id, err)
	}
}

func TestBackendOwnershipMigration(t *testing.T) {
	db := testdb.Empty(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	var beforeOwnership []dbmigrations.Migration
	for _, name := range names {
		if name >= "0017_backend_ownership.up.sql" {
			break
		}
		raw, err := dbmigrations.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		beforeOwnership = append(beforeOwnership, dbmigrations.Migration{Name: name, SQL: raw})
	}
	if err := dbmigrations.Apply(ctx, db, beforeOwnership, now); err != nil {
		t.Fatal(err)
	}
	at := now.Format(time.RFC3339)
	seedMinimumGraph(t, db)
	for _, id := range []string{"idle", "opencode", "rexy", "mixed"} {
		seedLegacyPlanningSession(t, db, id, id, at)
	}
	seedLegacyPlannerBinding(t, db, "opencode", "open-only", "svc_old", at)
	seedLegacyPlannerBinding(t, db, "rexy", "rexy-only", "rexy-planner", at)
	seedLegacyPlannerBinding(t, db, "mixed", "rexy-mixed", "rexy-planner", at)
	seedLegacyPlannerBinding(t, db, "mixed", "open-mixed", "svc_old", at)
	if err := dbmigrations.ApplyAll(ctx, db, now); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"idle": "opencode", "opencode": "opencode", "rexy": "rexy", "mixed": "legacy_mixed"} {
		var got string
		if err := db.QueryRow(`SELECT backend_engine FROM planning_sessions WHERE planning_session_id = ?`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("session %s backend = %q, want %q (err = %v)", id, got, want, err)
		}
	}
	_, err = db.Exec(`UPDATE planning_sessions SET backend_engine = 'opencode' WHERE planning_session_id = 'rexy'`)
	if err == nil || !strings.Contains(err.Error(), "backend is immutable") {
		t.Fatalf("changing Rexy session backend: %v", err)
	}
	var runBackend, advisorModel string
	if err := db.QueryRow(`SELECT backend_engine, rexy_advisor_model FROM workflow_runs LIMIT 1`).Scan(&runBackend, &advisorModel); err != nil || runBackend != "opencode" || advisorModel != "" {
		t.Fatalf("legacy workflow backend = %q, Rexy advisor model = %q, err = %v", runBackend, advisorModel, err)
	}
	if _, err := db.Exec(`UPDATE workflow_runs SET backend_engine = 'rexy'`); err == nil {
		t.Fatal("existing workflow accepted a different backend")
	}
}

func seedLegacyPlannerBinding(t *testing.T, db *sql.DB, session, invocation, instance, at string) {
	t.Helper()
	op := "op-" + invocation
	if _, err := db.Exec(`INSERT INTO planning_operations (operation_id, acp_run_id, planning_session_id, type, status, request_payload_json, created_at)
		VALUES (?, ?, ?, 'reply', 'failed', '{}', ?)`, op, op, session, at); err != nil {
		t.Fatalf("seed operation: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO planning_provider_invocations (planning_provider_invocation_id, planning_operation_id, planning_session_id, provider_session_id, invocation_state, completion_mode, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'settled_failed', 'server_response', ?, ?)`, invocation, op, session, invocation, at, at); err != nil {
		t.Fatalf("seed invocation: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO provider_requests (binding_id, planning_invocation_id, instance_id, generation, location, provider_session_id, profile_id, request_id, logical_session_id, lease_owner, lease_version, created_at)
		VALUES (?, ?, ?, ?, '/workspace', ?, 'profile', ?, ?, 'worker', 1, ?)`, invocation, invocation, instance, invocation, invocation, op, session, at); err != nil {
		t.Fatalf("seed binding: %v", err)
	}
}
