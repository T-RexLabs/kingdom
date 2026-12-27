package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kingdom/internal/api"
	gen "kingdom/internal/apigen"
	"kingdom/internal/core/workflow"
	"kingdom/internal/idempotency"
	"kingdom/internal/planning"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy/rexytest"
)

func TestNativeRexyOperatorResumeDispatchesExactCheckpoint(t *testing.T) {
	const (
		runID           = "run_native_rexy"
		nodeID          = "delegated_execution"
		sourceNodeRunID = "nr_native_rexy"
		sourceAttemptID = runID + ":" + nodeID + ":1"
		model           = "fixture-workflow-builder"
	)
	db := seedNativeRexyWorkflow(t, nodeID, workflow.NodeClassDelegatedExecution, "builder", model)
	mustExec(t, db, `UPDATE work_orders SET work_order_text='dispatch run using the Rexy resume fixture' WHERE work_order_id='order_native_rexy'`)
	rt := newNativeRexyFixtureRuntime(t, db, model)
	// Exercise explicit Resume, not the separate automatic retry policy.
	rt.orchestrator.retryEngine = nil
	advanceRexyFixtureWorkflow(t, rt)
	source := assertNativeRexySettlement(t, db, sourceNodeRunID)
	assertRexyFixtureGrant(t, db, source, "edit")
	advanceRexyFixtureWorkflow(t, rt)
	apiServer := newRexyResumeAPI(t, rt, model)
	plan := getRexyResumePlan(t, apiServer, runID)
	if !plan.Available || len(plan.Steps) != 1 || plan.Steps[0].NodeId != nodeID ||
		plan.Steps[0].SourceAttemptId == nil || *plan.Steps[0].SourceAttemptId != sourceAttemptID {
		t.Fatalf("HTTP Resume did not offer the exact frontier: %+v", plan)
	}
	assertRexyResumePOST(t, apiServer, runID, nodeID, runID+":"+nodeID+":0", http.StatusConflict)
	if replacements := countTestRows(t, db, `SELECT COUNT(*) FROM node_runs WHERE run_id=? AND attempt>1`, runID); replacements != 0 {
		t.Fatalf("stale confirmation queued %d replacement attempts", replacements)
	}
	assertRexyResumePOST(t, apiServer, runID, nodeID, sourceAttemptID, http.StatusAccepted)
	var targetNodeRunID string
	if err := db.QueryRow(`SELECT node_run_id FROM node_runs WHERE run_id=? AND node_id=? AND attempt=2`, runID, nodeID).Scan(&targetNodeRunID); err != nil {
		t.Fatalf("HTTP Resume did not queue attempt 2: %v", err)
	}

	advanceRexyFixtureWorkflow(t, rt)
	target := assertNativeRexySettlement(t, db, targetNodeRunID)
	assertRexyAdvisorResponse(t, rt.orchestrator, target, "Continued from the exact Rexy checkpoint.")
	var sameConversation, newAuthority bool
	err := db.QueryRow(`SELECT t.logical_session_id=s.logical_session_id AND t.provider_session_id=s.provider_session_id,
		t.binding_id<>s.binding_id AND t.run_invocation_id<>s.run_invocation_id
		FROM provider_requests t CROSS JOIN provider_requests s
		WHERE t.run_invocation_id=? AND s.run_invocation_id=?`, target, source).Scan(&sameConversation, &newAuthority)
	if err != nil || !sameConversation || !newAuthority {
		t.Fatalf("continuation must retain its conversation but receive fresh authority: same=%t fresh=%t err=%v", sameConversation, newAuthority, err)
	}
	if calls := countTestRows(t, db, `SELECT COUNT(*) FROM provider_tool_grants g JOIN provider_requests r ON r.binding_id=g.binding_id WHERE r.run_invocation_id=? AND g.tool='read' AND g.outcome='completed'`, target); calls != 1 {
		t.Fatalf("resumed request completed %d reads, want one", calls)
	}
	if calls := countTestRows(t, db, `SELECT COUNT(*) FROM provider_tool_grants g JOIN provider_requests r ON r.binding_id=g.binding_id WHERE r.run_invocation_id=? AND g.tool='edit'`, target); calls != 0 {
		t.Fatalf("resumed request replayed %d edits, want zero", calls)
	}
}

func TestNativeRexyOperatorResumeRejectsIncompleteTurn(t *testing.T) {
	const model = "fixture-workflow-builder"
	db := seedNativeRexyWorkflow(t, "delegated_execution", workflow.NodeClassDelegatedExecution, "builder", model)
	mustExec(t, db, `UPDATE work_orders SET work_order_text='dispatch run using the Rexy resume fixture with an incomplete second turn' WHERE work_order_id='order_native_rexy'`)
	rt := newNativeRexyFixtureRuntime(t, db, model)
	rt.orchestrator.retryEngine = nil
	advanceRexyFixtureWorkflow(t, rt)
	source := assertNativeRexySettlement(t, db, "nr_native_rexy")
	if incomplete := countTestRows(t, db, `SELECT COUNT(*) FROM rexy_workflow_boundaries b
		JOIN provider_requests r ON r.binding_id=b.binding_id
		WHERE r.run_invocation_id=? AND b.turn_index=2 AND b.transcript IS NULL`, source); incomplete != 1 {
		t.Fatalf("expected the accepted second turn to invalidate the first transcript; found %d incomplete boundaries", incomplete)
	}
	advanceRexyFixtureWorkflow(t, rt)
	const runID = "run_native_rexy"
	apiServer := newRexyResumeAPI(t, rt, model)
	plan := getRexyResumePlan(t, apiServer, runID)
	if plan.Available || len(plan.Steps) != 1 || plan.Steps[0].UnavailableReason == nil ||
		!strings.Contains(*plan.Steps[0].UnavailableReason, "load completed Rexy turn") {
		t.Fatalf("an incomplete turn must not be resumable: %+v", plan)
	}
	assertRexyResumePOST(t, apiServer, runID, "delegated_execution", runID+":delegated_execution:1", http.StatusConflict)
	if replacements := countTestRows(t, db, `SELECT COUNT(*) FROM node_runs WHERE run_id=? AND attempt>1`, runID); replacements != 0 {
		t.Fatalf("incomplete checkpoint queued %d replacement attempts", replacements)
	}
	advanceRexyFixtureWorkflow(t, rt)
	if requests := countTestRows(t, db, `SELECT COUNT(*) FROM provider_requests WHERE run_invocation_id IS NOT NULL`); requests != 1 {
		t.Fatalf("an incomplete boundary led to fallback dispatch: %d requests", requests)
	}
}

const rexyResumeCredential = "rexy-resume-fixture-credential"

func newRexyResumeAPI(t *testing.T, rt *Runtime, model string) http.Handler {
	t.Helper()
	server, err := api.NewHandler(api.ServerConfig{
		DB:                   rt.db,
		BasePath:             "/api/v1",
		ProjectRoot:          t.TempDir(),
		ProviderEngine:       "rexy",
		ProviderModelCatalog: api.NewFixedProviderModelCatalog([]provider.Model{{ID: model, ProviderID: "openai"}}),
		PlannerAgent:         planning.NewRexyAgent(rexytest.Binary(t), model, nil),
		FixedPlanningModel:   model,
		OperatorCredential:   []byte(rexyResumeCredential),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Close(ctx); err != nil {
			t.Errorf("close Resume API: %v", err)
		}
	})
	return server
}

func getRexyResumePlan(t *testing.T, handler http.Handler, runID string) gen.RunResumePlan {
	t.Helper()
	path := "/api/v1/runs/" + runID + "/resume"
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = "127.0.0.1:49152"
	rejected := httptest.NewRecorder()
	handler.ServeHTTP(rejected, request)
	if rejected.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated Resume GET = %d: %s", rejected.Code, rejected.Body)
	}

	request.Header.Set("Authorization", "Bearer "+rexyResumeCredential)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("Resume GET = %d: %s", response.Code, response.Body)
	}
	var plan gen.RunResumePlan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func assertRexyResumePOST(t *testing.T, handler http.Handler, runID, nodeID, sourceAttemptID string, wantStatus int) {
	t.Helper()
	body, err := json.Marshal(gen.ResumeRunRequest{
		Reason: "Continue saved work.",
		Steps:  []gen.ResumeRunStep{{NodeId: nodeID, SourceAttemptId: sourceAttemptID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	key, err := idempotency.Generate("test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+runID+"/resume", bytes.NewReader(body))
	request.RemoteAddr = "127.0.0.1:49152"
	request.Header.Set("Authorization", "Bearer "+rexyResumeCredential)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != wantStatus {
		t.Fatalf("Resume POST = %d, want %d: %s", response.Code, wantStatus, response.Body)
	}
	if wantStatus != http.StatusAccepted {
		return
	}
	var result gen.ResumeRunResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.ResumeEnqueued || result.RunId != runID || len(result.ResumedNodeIds) != 1 || result.ResumedNodeIds[0] != nodeID {
		t.Fatalf("Resume POST accepted an unexpected frontier: %+v", result)
	}
}
