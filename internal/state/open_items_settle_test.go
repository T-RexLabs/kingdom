package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/testutil/testdb"
)

// seedOpenItemsStepReady seeds a run whose plan settled with the given
// structured payload and whose Open Items step is ready.
func seedOpenItemsStepReady(t *testing.T, db *sql.DB, planStructured string) {
	t.Helper()
	at := "2026-03-01T12:00:00Z"
	for _, role := range []string{"plan-author", "coordinator"} {
		mustExec(t, db, fmt.Sprintf(`INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('%s', '%s', 0, '%s')`, role, role, at))
		mustExec(t, db, fmt.Sprintf(`INSERT INTO agents (agent_id, role_id, display_name, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES ('agent_%s', '%s', '%s', 'idle', NULL, 0, '%s', '%s')`, role, role, role, at, at))
	}
	mustExec(t, db, fmt.Sprintf(`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('wo_oi', 'Open items', 'text', '{}', '%s')`, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wfdef_oi', 'work-order-v1', '1', '{}', '%s')`, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES ('run_oi', NULL, 'wo_oi', 'wfdef_oi', 'running', 'approved', 1, '%s', '%s')`, at, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_oi_plan', 'wfdef_oi', 'plan_drafting', 'plan-author', 'plan_drafting', '%s'), ('wn_oi_items', 'wfdef_oi', 'open_items', 'coordinator', 'open_items', '%s')`, at, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version) VALUES ('nr_oi_plan', 'run_oi', 'plan_drafting', 1, 1, 'succeeded', 'plan-author', 'agent_plan-author', 1), ('nr_oi_items', 'run_oi', 'open_items', 1, 1, 'ready', 'coordinator', 'agent_coordinator', 1)`))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, execution_mode, completion_mode, created_at, updated_at, committed_at) VALUES ('run_oi:plan_drafting:1', 'run_oi', 'nr_oi_plan', 'committed_success', 'provider_backed', 'server_response', '%[1]s', '%[1]s', '%[1]s')`, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO provider_invocations (provider_invocation_id, attempt_id, run_id, node_run_id, invocation_state, completion_mode, created_at, updated_at) VALUES ('inv_oi_plan', 'run_oi:plan_drafting:1', 'run_oi', 'nr_oi_plan', 'settled_success', 'server_response', '%[1]s', '%[1]s')`, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO provider_completion_evidence (evidence_id, provider_invocation_id, attempt_id, run_id, node_run_id, evidence_kind, payload_json, created_at) VALUES ('ev_oi_plan', 'inv_oi_plan', 'run_oi:plan_drafting:1', 'run_oi', 'nr_oi_plan', 'stream_observation', '{}', '%s')`, at))
	mustExec(t, db, fmt.Sprintf(`INSERT INTO provider_completion_settlements (settlement_id, provider_invocation_id, attempt_id, run_id, node_run_id, outcome, primary_evidence_id, structured_payload_json, settled_at, created_at) VALUES ('set_oi_plan', 'inv_oi_plan', 'run_oi:plan_drafting:1', 'run_oi', 'nr_oi_plan', 'success', 'ev_oi_plan', '%[1]s', '%[2]s', '%[2]s')`, planStructured, at))
	mustExec(t, db, `UPDATE attempt_executions SET canonical_settlement_id = 'set_oi_plan' WHERE attempt_id = 'run_oi:plan_drafting:1'`)
}

func settleOpenItemsWithoutRunning(svc *TransitionService) error {
	return svc.RecordSettledWithoutRunning(context.Background(), SettleWithoutRunningRequest{Transition: TransitionRequest{
		TransitionID:    "tr_oi_settled",
		EventID:         "evt_oi_settled",
		RunID:           "run_oi",
		NodeRunID:       sql.NullString{String: "nr_oi_items", Valid: true},
		Entity:          EntityTypeNode,
		FromState:       "ready",
		ToState:         "succeeded",
		ActorID:         "runtime_orchestrator",
		RoleID:          "coordinator",
		AuthoritySource: "runtime.orchestrator",
		ReasonCode:      workflow.ReasonCodeNoOpenItemsRaised,
		ReasonText:      "no step raised an Open Item; not run",
		CorrelationID:   "corr_oi",
		CausationID:     "caus_oi",
		OccurredAt:      "2026-03-01T12:05:00Z",
		AttemptID:       "run_oi:open_items:1",
		SchemaVersion:   "v1",
		EventType:       "attempt.succeeded",
		EventSeq:        1,
		PayloadJSON:     `{"status":"ok"}`,
	}})
}

func TestOpenItemsStepSettlesWithoutRunningOnlyWhenNothingWasRaised(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		structured string
		allowed    bool
	}{
		{"nothing raised", `{}`, true},
		{"an item raised", `{"open_items":["The director must approve the limits."]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Open(t)
			seedOpenItemsStepReady(t, db, tc.structured)
			err := settleOpenItemsWithoutRunning(NewTransitionService(db, nil))
			var illegal *IllegalTransitionError
			if tc.allowed && err != nil {
				t.Fatalf("settle: %v", err)
			}
			if !tc.allowed && !errors.As(err, &illegal) {
				t.Fatalf("settle with a raised item = %v; want an illegal transition", err)
			}
		})
	}
}
