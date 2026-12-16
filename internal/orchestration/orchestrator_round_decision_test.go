package orchestration

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/workflow"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/state"
	"kingdom/internal/testutil/testdb"
)

// seedReviewAtLimit seeds a running Stop and Ask Me run whose review has used
// its one round: attempt 1 asked for rework and attempt 2 is ready.
func seedReviewAtLimit(t *testing.T, db *sql.DB) {
	t.Helper()
	now := "2026-03-01T12:00:00Z"
	for _, statement := range []string{
		fmt.Sprintf(`INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('reviewer', 'Reviewer', 0, '%s')`, now),
		fmt.Sprintf(`INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('plan-author', 'Plan Author', 1, '%s')`, now),
		fmt.Sprintf(`INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('governance', 'Governance', 0, '%[1]s'), ('operator', 'Operator', 0, '%[1]s')`, now),
		fmt.Sprintf(`INSERT INTO agents (agent_id, role_id, display_name, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES (%q, 'governance', 'Governance', 'idle', NULL, 0, '%s', '%s')`, deterministicAgentIDForRole("governance"), now, now),
		fmt.Sprintf(`INSERT INTO agents (agent_id, role_id, display_name, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES ('agent_reviewer', 'reviewer', 'Reviewer', 'idle', NULL, 0, '%s', '%s')`, now, now),
		fmt.Sprintf(`INSERT INTO agents (agent_id, role_id, display_name, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES (%q, 'plan-author', 'Council', 'idle', NULL, 0, '%s', '%s')`, deterministicAgentIDForRole("plan-author"), now, now),
		fmt.Sprintf(`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work_order_ask', 'Ask', 'text', '{}', '%s')`, now),
		fmt.Sprintf(`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wfdef_ask', 'work-order-v1', '1', '{}', '%s')`, now),
		fmt.Sprintf(`INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, max_execution_review_cycles, when_rounds_run_out, row_version, created_at, updated_at) VALUES ('run_ask', NULL, 'work_order_ask', 'wfdef_ask', 'running', 'approved', 1, 'stop_and_ask', 1, '%s', '%s')`, now, now),
		fmt.Sprintf(`INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_ask', 'wfdef_ask', 'review', 'reviewer', 'execution_review', '%s')`, now),
		fmt.Sprintf(`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version, started_at, finished_at) VALUES ('nr_ask_1', 'run_ask', 'review', 1, 1, 'failed', 'reviewer', 'agent_reviewer', 1, '%s', '%s')`, now, now),
		fmt.Sprintf(`INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, execution_mode, completion_mode, failure_code, failure_text, created_at, updated_at, started_at, terminal_observed_at, committed_at) VALUES ('run_ask:review:1', 'run_ask', 'nr_ask_1', 'committed_failure', 'provider_backed', 'server_response', 'execution_review_rework', 'review requested rework', '%s', '%s', '%s', '%s', '%s')`, now, now, now, now, now),
		`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version, started_at, finished_at) VALUES ('nr_ask_2', 'run_ask', 'review', 2, 2, 'ready', 'reviewer', 'agent_reviewer', 1, NULL, NULL)`,
	} {
		mustExec(t, db, statement)
	}
}

func roundDecisionLoop(t *testing.T, db *sql.DB, adapter *sequenceExecutionAdapter) *orchestrationLoop {
	return &orchestrationLoop{
		db:             db,
		transition:     state.NewTransitionService(db, nil),
		mailbox:        state.NewMailboxStore(db, nil),
		validator:      state.NewWorkerOutputValidator(db, loadOrchestrationSchemaSet(t)),
		executionStore: executionstore.New(db),
		provider:       fixtureProvider(db, adapter),
		now:            func() time.Time { return time.Date(2026, 3, 1, 12, 0, 10, 0, time.UTC) },
	}
}

func dispatchReadyReview(t *testing.T, loop *orchestrationLoop) {
	t.Helper()
	err := loop.dispatchNodeAttempt(context.Background(), runSnapshot{RunID: "run_ask", RunStatus: "running", PlanState: "approved"},
		nodeDefinition{NodeID: "review", RequiredRole: "reviewer", NodeClass: "execution_review"},
		nodeAttempt{NodeRunID: "nr_ask_2", NodeID: "review", Attempt: 2, Wave: 2, RequiredRole: "reviewer", AgentID: "agent_reviewer"},
		"2026-03-01T12:00:10Z")
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if _, err := loop.drainExecutionOutbox(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
}

func reviewNodeStatus(t *testing.T, db *sql.DB) string {
	t.Helper()
	var status string
	if err := db.QueryRow(`SELECT node_status FROM node_runs WHERE node_run_id = 'nr_ask_2'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// Under Stop and Ask Me, a review that has used its rounds waits for the
// Operator instead of running or passing, and asks only once.
func TestStopAndAskWaitsForTheOperatorAtTheLimit(t *testing.T) {
	t.Parallel()
	db := testdb.Open(t)
	seedReviewAtLimit(t, db)
	adapter := &sequenceExecutionAdapter{outputs: []string{"VERDICT: PASS"}}
	loop := roundDecisionLoop(t, db, adapter)

	dispatchReadyReview(t, loop)
	dispatchReadyReview(t, loop)

	if adapter.callsCount() != 0 || reviewNodeStatus(t, db) != "ready" {
		t.Fatalf("the review must wait undispatched: calls=%d status=%s", adapter.callsCount(), reviewNodeStatus(t, db))
	}
	var awaiting string
	if err := db.QueryRow(`SELECT awaiting_round_decision FROM workflow_runs WHERE run_id = 'run_ask'`).Scan(&awaiting); err != nil {
		t.Fatal(err)
	}
	if awaiting != "execution_review" {
		t.Fatalf("awaiting_round_decision = %q", awaiting)
	}
	var requests int
	if err := db.QueryRow(`SELECT COUNT(*) FROM events WHERE run_id = 'run_ask' AND event_type = 'approval.recorded' AND reason_code = 'round_decision_requested'`).Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("expected one request to the Operator, got %d", requests)
	}
}

// The Operator's answer decides the waiting review: continue settles it
// without running; one more round lets it be dispatched.
func TestStopAndAskFollowsTheOperatorsDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		decision    state.RoundDecision
		wantHandled bool
		wantStatus  string
	}{
		{state.RoundDecisionContinue, true, "succeeded"},
		{state.RoundDecisionOneMoreRound, false, "ready"},
	} {
		t.Run(string(tc.decision), func(t *testing.T) {
			t.Parallel()
			db := testdb.Open(t)
			seedReviewAtLimit(t, db)
			adapter := &sequenceExecutionAdapter{outputs: []string{"VERDICT: PASS"}}
			loop := roundDecisionLoop(t, db, adapter)
			dispatchReadyReview(t, loop)

			if _, err := loop.transition.RecordRoundDecision(context.Background(), state.RecordRoundDecisionRequest{DecisionID: "decision-1", RunID: "run_ask", Decision: tc.decision, ActorID: "operator", RoleID: "operator", CreatedAt: "2026-03-01T12:01:00Z"}); err != nil {
				t.Fatal(err)
			}
			handled, err := loop.maybeAutoSucceedLoopCappedReadyNode(context.Background(), runSnapshot{RunID: "run_ask", RunStatus: "running", PlanState: "approved"},
				nodeDefinition{NodeID: "review", RequiredRole: "reviewer", NodeClass: "execution_review"},
				nodeAttempt{NodeRunID: "nr_ask_2", NodeID: "review", Attempt: 2, Wave: 2, RequiredRole: "reviewer", AgentID: "agent_reviewer"},
				"2026-03-01T12:01:10Z")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loop.drainExecutionOutbox(context.Background()); err != nil {
				t.Fatal(err)
			}
			if handled != tc.wantHandled || reviewNodeStatus(t, db) != tc.wantStatus {
				t.Fatalf("handled=%t status=%s, want %t %s", handled, reviewNodeStatus(t, db), tc.wantHandled, tc.wantStatus)
			}
			if _, err := loop.transition.RecordRoundDecision(context.Background(), state.RecordRoundDecisionRequest{DecisionID: "decision-2", RunID: "run_ask", Decision: tc.decision, ActorID: "operator", RoleID: "operator", CreatedAt: "2026-03-01T12:02:00Z"}); err != state.ErrNoRoundDecisionPending {
				t.Fatalf("a second answer must find nothing pending, got %v", err)
			}
		})
	}
}

// After Continue, the review is settled with the Operator as its cause: its
// reason code, the attempt's not-rerun cause and its response all say so.
func TestStopAndAskContinueRecordsTheOperatorAsTheCause(t *testing.T) {
	t.Parallel()
	db := testdb.Open(t)
	seedReviewAtLimit(t, db)
	loop := roundDecisionLoop(t, db, &sequenceExecutionAdapter{outputs: []string{"VERDICT: PASS"}})
	dispatchReadyReview(t, loop)
	if _, err := loop.transition.RecordRoundDecision(context.Background(), state.RecordRoundDecisionRequest{DecisionID: "decision-1", RunID: "run_ask", Decision: state.RoundDecisionContinue, ActorID: "operator", RoleID: "operator", CreatedAt: "2026-03-01T12:01:00Z"}); err != nil {
		t.Fatal(err)
	}
	dispatchReadyReview(t, loop)

	var reasonCode string
	if err := db.QueryRow(`SELECT reason_code FROM events WHERE node_run_id = 'nr_ask_2' AND event_type = 'attempt.succeeded'`).Scan(&reasonCode); err != nil {
		t.Fatal(err)
	}
	if reasonCode != workflow.NotRerunReasonCode(workflow.NodeClassExecutionReview, workflow.OperatorContinued) {
		t.Fatalf("reason code = %q, want the Operator's", reasonCode)
	}
	detail, found, err := executionstore.New(db).GetRunExecutionDetail(context.Background(), "run_ask", "run_ask:review:2")
	if err != nil || !found || detail.NotRerunCause != workflow.OperatorContinued {
		t.Fatalf("attempt cause: found=%t cause=%q err=%v", found, detail.NotRerunCause, err)
	}
	var response string
	if err := db.QueryRow(`SELECT json_extract(payload_json, '$.response_full') FROM mailbox_messages WHERE run_id = 'run_ask' AND json_extract(payload_json, '$.communication_type') = 'response_received'`).Scan(&response); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(response, "You chose to continue without review") {
		t.Fatalf("response = %q", response)
	}
}

// An answer recorded after the orchestrator read the settings settles the
// question: the stale request must not ask again.
func TestRequestRoundDecisionIgnoresAQuestionAnsweredSinceTheSettingsWereRead(t *testing.T) {
	t.Parallel()
	db := testdb.Open(t)
	seedReviewAtLimit(t, db)
	loop := roundDecisionLoop(t, db, &sequenceExecutionAdapter{})
	ctx := context.Background()
	request := state.RoundDecisionRequest{RunID: "run_ask", NodeClass: "execution_review", Answers: 0, ReasonText: "review used its 1 round", OccurredAt: "2026-03-01T12:00:10Z"}

	if requested, err := loop.transition.RequestRoundDecision(ctx, request); err != nil || !requested {
		t.Fatalf("first request: requested=%t err=%v", requested, err)
	}
	if _, err := loop.transition.RecordRoundDecision(ctx, state.RecordRoundDecisionRequest{DecisionID: "d1", RunID: "run_ask", Decision: state.RoundDecisionOneMoreRound, ActorID: "operator", RoleID: "operator", CreatedAt: "2026-03-01T12:01:00Z"}); err != nil {
		t.Fatal(err)
	}
	if requested, err := loop.transition.RequestRoundDecision(ctx, request); err != nil || requested {
		t.Fatalf("a request based on settings read before the answer must not ask again: requested=%t err=%v", requested, err)
	}
	request.Answers = 1
	if requested, err := loop.transition.RequestRoundDecision(ctx, request); err != nil || !requested {
		t.Fatalf("a request that knows the answer may ask again: requested=%t err=%v", requested, err)
	}
	var key string
	if err := db.QueryRow(`SELECT pending_approval_key FROM workflow_runs WHERE run_id = 'run_ask'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != "round:execution_review:1" {
		t.Fatalf("pending_approval_key = %q", key)
	}
}

// QA and security share one round and one question: both wait while it is
// open, and one answer releases both.
func TestStopAndAskValidatorsShareOneQuestion(t *testing.T) {
	t.Parallel()
	db := testdb.Open(t)
	now := "2026-03-01T12:00:00Z"
	for _, statement := range []string{
		fmt.Sprintf(`INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('qa-validator', 'QA', 0, '%[1]s'), ('security-validator', 'Security', 0, '%[1]s'), ('builder', 'Builder', 1, '%[1]s'), ('plan-author', 'Plan Author', 1, '%[1]s'), ('governance', 'Governance', 0, '%[1]s'), ('operator', 'Operator', 0, '%[1]s')`, now),
		fmt.Sprintf(`INSERT INTO agents (agent_id, role_id, display_name, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES ('agent_qa', 'qa-validator', 'QA', 'idle', NULL, 0, '%[1]s', '%[1]s'), ('agent_security', 'security-validator', 'Security', 'idle', NULL, 0, '%[1]s', '%[1]s'), (%[2]q, 'plan-author', 'Council', 'idle', NULL, 0, '%[1]s', '%[1]s')`, now, deterministicAgentIDForRole("plan-author")),
		fmt.Sprintf(`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('wo_v', 'V', 'text', '{}', '%s')`, now),
		fmt.Sprintf(`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wf_v', 'work-order-v1', '1', '{}', '%s')`, now),
		fmt.Sprintf(`INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, max_validation_rework_cycles, when_rounds_run_out, row_version, created_at, updated_at) VALUES ('run_v', NULL, 'wo_v', 'wf_v', 'running', 'approved', 1, 'stop_and_ask', 1, '%[1]s', '%[1]s')`, now),
		fmt.Sprintf(`INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_build', 'wf_v', 'implementation', 'builder', 'delegated_execution', '%[1]s'), ('wn_qa', 'wf_v', 'qa', 'qa-validator', 'validation_gates', '%[1]s'), ('wn_sec', 'wf_v', 'security', 'security-validator', 'validation_gates', '%[1]s')`, now),
		fmt.Sprintf(`INSERT INTO workflow_edges (workflow_edge_id, workflow_definition_id, from_node_id, to_node_id, on_condition, created_at) VALUES ('we_qa', 'wf_v', 'implementation', 'qa', 'success', '%[1]s'), ('we_sec', 'wf_v', 'implementation', 'security', 'success', '%[1]s')`, now),
		fmt.Sprintf(`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version, started_at, finished_at) VALUES ('nr_qa_1', 'run_v', 'qa', 1, 1, 'failed', 'qa-validator', 'agent_qa', 1, '%[1]s', '%[1]s'), ('nr_sec_1', 'run_v', 'security', 1, 1, 'succeeded', 'security-validator', 'agent_security', 1, '%[1]s', '%[1]s')`, now),
		fmt.Sprintf(`INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, execution_mode, completion_mode, failure_code, failure_text, created_at, updated_at, started_at, terminal_observed_at, committed_at) VALUES ('run_v:qa:1', 'run_v', 'nr_qa_1', 'committed_failure', 'provider_backed', 'server_response', 'validation_gate_rework', 'rework', '%[1]s', '%[1]s', '%[1]s', '%[1]s', '%[1]s')`, now),
		`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version, started_at, finished_at) VALUES ('nr_qa_2', 'run_v', 'qa', 2, 2, 'ready', 'qa-validator', 'agent_qa', 1, NULL, NULL), ('nr_sec_2', 'run_v', 'security', 2, 2, 'ready', 'security-validator', 'agent_security', 1, NULL, NULL)`,
	} {
		mustExec(t, db, statement)
	}
	loop := roundDecisionLoop(t, db, &sequenceExecutionAdapter{outputs: []string{"VERDICT: PASS"}})
	ctx := context.Background()
	settle := func(nodeID, nodeRunID, role, agent string) bool {
		handled, err := loop.maybeAutoSucceedLoopCappedReadyNode(ctx, runSnapshot{RunID: "run_v", RunStatus: "running", PlanState: "approved"},
			nodeDefinition{NodeID: nodeID, RequiredRole: role, NodeClass: "validation_gates"},
			nodeAttempt{NodeRunID: nodeRunID, NodeID: nodeID, Attempt: 2, Wave: 2, RequiredRole: role, AgentID: agent}, "2026-03-01T12:00:10Z")
		if err != nil {
			t.Fatal(err)
		}
		return handled
	}
	if !settle("qa", "nr_qa_2", "qa-validator", "agent_qa") || !settle("security", "nr_sec_2", "security-validator", "agent_security") {
		t.Fatal("both validators must wait for the Operator")
	}
	var requests int
	if err := db.QueryRow(`SELECT COUNT(*) FROM events WHERE run_id = 'run_v' AND reason_code = 'round_decision_requested'`).Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("expected one shared question, got %d", requests)
	}
	if _, err := loop.transition.RecordRoundDecision(ctx, state.RecordRoundDecisionRequest{DecisionID: "d1", RunID: "run_v", Decision: state.RoundDecisionOneMoreRound, ActorID: "operator", RoleID: "operator", CreatedAt: "2026-03-01T12:01:00Z"}); err != nil {
		t.Fatal(err)
	}
	if settle("qa", "nr_qa_2", "qa-validator", "agent_qa") || settle("security", "nr_sec_2", "security-validator", "agent_security") {
		t.Fatal("one more round must release both validators to run")
	}
}
