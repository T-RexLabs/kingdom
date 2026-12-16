package api

import (
	"encoding/json"
	"net/http"
	"testing"

	gen "kingdom/internal/apigen"
)

func listRunIDs(t *testing.T, handler http.Handler, filter string) map[string]bool {
	t.Helper()
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs?state_filter=" + filter})
	if res.Code != http.StatusOK {
		t.Fatalf("list %s: %d %s", filter, res.Code, res.Body.String())
	}
	var payload runListResponse
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, item := range payload.Items {
		ids[item.RunId] = true
	}
	return ids
}

// A run waiting on a gate that used its rounds shows as awaiting the
// Operator's decision, whatever its approval setting, and takes one answer.
func TestServerRoundDecisionWaitsForTheOperatorAndTakesOneAnswer(t *testing.T) {
	t.Parallel()

	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	decide := func(key string) int {
		return performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs/" + runID + "/round-decision", body: map[string]any{"decision": "one_more_round"}, idempotencyKey: key}).Code
	}
	if code := decide("idem-round-decision-early"); code != http.StatusConflict {
		t.Fatalf("an answer with nothing pending must be 409, got %d", code)
	}

	mustExecSQL(t, db, `UPDATE workflow_runs SET run_status = 'running', plan_state = 'approved', autonomous_approvals = 1, awaiting_round_decision = 'execution_review' WHERE run_id = ?`, runID)

	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID})
	var run gen.RunDetailSummary
	if err := json.Unmarshal(res.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if run.DisplayState != gen.RunDisplayStateAwaitingRoundDecision || run.AwaitingRoundDecision == nil || *run.AwaitingRoundDecision != gen.ExecutionReview {
		t.Fatalf("expected the run to await a review decision, got %s %v", run.DisplayState, run.AwaitingRoundDecision)
	}
	if run.RoundDecision == nil || run.RoundDecision.Gate != gen.ExecutionReview {
		t.Fatalf("expected the round decision details, got %+v", run.RoundDecision)
	}
	if !listRunIDs(t, handler, "awaiting_human_decision")[runID] || listRunIDs(t, handler, "running")[runID] {
		t.Fatal("a run waiting for a round decision belongs under Awaiting Your Decision, not Running")
	}

	if code := decide("idem-round-decision-1"); code != http.StatusCreated {
		t.Fatalf("answer: %d", code)
	}
	var awaiting, decision string
	if err := db.QueryRow(`SELECT wr.awaiting_round_decision, d.decision FROM workflow_runs wr JOIN run_round_decisions d ON d.run_id = wr.run_id WHERE wr.run_id = ?`, runID).Scan(&awaiting, &decision); err != nil {
		t.Fatal(err)
	}
	if awaiting != "" || decision != "one_more_round" {
		t.Fatalf("awaiting=%q decision=%q", awaiting, decision)
	}
	if code := decide("idem-round-decision-2"); code != http.StatusConflict {
		t.Fatalf("a second answer must be 409, got %d", code)
	}
}

// Stopping a waiting run ends its question, so a run reopened later never
// shows a stale one.
func TestServerCancellingAWaitingRunEndsItsRoundDecision(t *testing.T) {
	t.Parallel()

	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	mustExecSQL(t, db, `UPDATE workflow_runs SET run_status = 'running', plan_state = 'approved', awaiting_round_decision = 'validation_gates' WHERE run_id = ?`, runID)

	res := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs/" + runID + "/cancel", body: map[string]any{"reason": "stop at the limit"}, idempotencyKey: "idem-cancel-waiting-run"})
	if res.Code >= 300 {
		t.Fatalf("cancel: %d %s", res.Code, res.Body.String())
	}
	var status, awaiting string
	if err := db.QueryRow(`SELECT run_status, awaiting_round_decision FROM workflow_runs WHERE run_id = ?`, runID).Scan(&status, &awaiting); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || awaiting != "" {
		t.Fatalf("status=%s awaiting=%q, want cancelled with no pending question", status, awaiting)
	}
}
