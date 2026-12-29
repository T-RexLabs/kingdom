package state

import (
	"context"
	"database/sql"
	"slices"
	"testing"
)

func removableSessions(t *testing.T, db *sql.DB) []string {
	t.Helper()
	sessions, err := NewProviderSessionLedger(db).RemovableSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

// The fixture's failed run has one settled builder attempt whose checkpoint
// Resume would continue, in the session "shared-session".
func failedRunSessionFixture(t *testing.T) *sql.DB {
	t.Helper()
	db := blockedResumeSessionFixture(t)
	pinResumeRunConfiguration(t, db)
	return db
}

// Without a pinned agent configuration, Resume is never available.
func blockedResumeSessionFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, _, _ := resumeReplayFixture(t)
	mustExec(t, db, `UPDATE provider_invocations SET invocation_state='settled_failed'`)
	return db
}

func TestProviderSessionLedgerKeepsTheSessionsResumeWouldContinue(t *testing.T) {
	db := failedRunSessionFixture(t)
	if got := removableSessions(t, db); len(got) != 0 {
		t.Fatalf("removable = %v, want the resume source kept", got)
	}
}

func TestProviderSessionLedgerReleasesSessionsNoRunCanContinue(t *testing.T) {
	for _, scenario := range []struct {
		name, setup string
		fixture     func(*testing.T) *sql.DB
	}{
		{"succeeded run", `UPDATE workflow_runs SET run_status='succeeded'`, failedRunSessionFixture},
		{"step not interrupted", `UPDATE node_runs SET node_status='succeeded'`, failedRunSessionFixture},
		{"resume never available", "", blockedResumeSessionFixture},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db := scenario.fixture(t)
			if scenario.setup != "" {
				mustExec(t, db, scenario.setup)
			}
			if got := removableSessions(t, db); !slices.Equal(got, []string{"shared-session"}) {
				t.Fatalf("removable = %v, want shared-session", got)
			}
		})
	}
}

func TestProviderSessionLedgerWaitsForTheRunAndTheRequest(t *testing.T) {
	for _, scenario := range []struct{ name, setup string }{
		// Only an ended run can be resumed, so a running run may still need
		// any of its sessions.
		{"running run", `UPDATE workflow_runs SET run_status='running'`},
		{"open request", `UPDATE workflow_runs SET run_status='succeeded'; UPDATE provider_invocations SET invocation_state='open'`},
		// An ended run is still settling while a step projects its stop,
		// cancels its request, or captures the checkpoint Resume needs.
		{"step still running", `UPDATE node_runs SET node_status='running'`},
		{"cancellation pending", `INSERT INTO attempt_cancel_outbox(cancel_outbox_id,attempt_id,run_id,node_run_id,session_id,status,requested_at,created_at,updated_at) SELECT 'cancel',attempt_id,run_id,node_run_id,'conversation','pending',created_at,created_at,created_at FROM attempt_executions`},
		{"checkpoint not captured", `DROP TRIGGER attempt_resume_checkpoints_retained; DELETE FROM attempt_resume_checkpoints`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db := failedRunSessionFixture(t)
			mustExec(t, db, scenario.setup)
			if got := removableSessions(t, db); len(got) != 0 {
				t.Fatalf("removable = %v, want none", got)
			}
		})
	}
}

func TestProviderSessionLedgerReleasesSettledPlanningSessions(t *testing.T) {
	ctx := context.Background()
	store, operation, activation := newPlanningRequestActivation(t)
	if _, err := store.ActivatePlanningProviderInvocation(ctx, activation); err != nil {
		t.Fatal(err)
	}
	if got := removableSessions(t, store.db); len(got) != 0 {
		t.Fatalf("removable = %v, want an open planning request kept", got)
	}
	seedPlanningRequestSettledFixture(t, store, operation, activation)
	want := []string{planningRequestIdentity().SessionID}
	if got := removableSessions(t, store.db); !slices.Equal(got, want) {
		t.Fatalf("removable = %v, want %v", got, want)
	}
	// Deleting the chat removes its requests; the session is still owed.
	if deleted, err := store.DeleteSession(ctx, operation.PlanningSessionID); err != nil || !deleted {
		t.Fatalf("delete planning session: %t %v", deleted, err)
	}
	if got := removableSessions(t, store.db); !slices.Equal(got, want) {
		t.Fatalf("removable after chat deletion = %v, want %v", got, want)
	}
	ledger := NewProviderSessionLedger(store.db)
	for range 2 {
		if err := ledger.MarkSessionsRemoved(ctx, want); err != nil {
			t.Fatal(err)
		}
	}
	if got := removableSessions(t, store.db); len(got) != 0 {
		t.Fatalf("removable after removal = %v, want none", got)
	}
}

func TestProviderSessionLedgerForgetsRemovedRunSessions(t *testing.T) {
	db := failedRunSessionFixture(t)
	mustExec(t, db, `UPDATE workflow_runs SET run_status='succeeded'`)
	if err := NewProviderSessionLedger(db).MarkSessionsRemoved(context.Background(), []string{"shared-session"}); err != nil {
		t.Fatal(err)
	}
	if got := removableSessions(t, db); len(got) != 0 {
		t.Fatalf("removable = %v, want none once removed", got)
	}
}
