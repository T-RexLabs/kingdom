package api

import (
	"encoding/json"
	"net/http"
	"testing"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/workflow"
)

func TestServerCreateRunKeepsItsInternetAccess(t *testing.T) {
	t.Parallel()
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{ProjectRoot: repoRootForAPITests(t)})
	publishRes := performJSONRequest(t, handler, requestSpec{
		method: http.MethodPost, path: "/api/v1/workflows/publish", idempotencyKey: "internet-workflow",
		body: map[string]any{
			"workflow_id": workflow.DefaultWorkflowID, "version": "internet-v1",
			"definition_json": map[string]any{
				"version": "v1", "workflow_id": workflow.DefaultWorkflowID, "edges": []map[string]any{},
				"nodes": []map[string]any{{"node_id": "kickoff", "required_role": "plan-author", "node_class": "execution_kickoff"}},
			},
		},
	})
	if publishRes.Code != http.StatusCreated {
		t.Fatalf("publish workflow: %d (%s)", publishRes.Code, publishRes.Body.String())
	}
	createRun := func(key string, access any, status int) gen.RunSummary {
		t.Helper()
		workOrderRes := performJSONRequest(t, handler, requestSpec{
			method: http.MethodPost, path: "/api/v1/work-orders", idempotencyKey: key + "-work-order",
			body: map[string]any{"work_order_title": "Internet", "work_order_text": "Reach the web"},
		})
		var workOrder gen.CreateWorkOrderResult
		if err := json.Unmarshal(workOrderRes.Body.Bytes(), &workOrder); err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"work_order_id": workOrder.WorkOrderId, "publish_mode": "direct", "model_selection": defaultTestRunModelSelectionBody()}
		if access != nil {
			body["internet_access"] = access
		}
		runRes := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs", idempotencyKey: key, body: body})
		if runRes.Code != status {
			t.Fatalf("create run with %v: status %d (%s)", access, runRes.Code, runRes.Body.String())
		}
		var run gen.RunSummary
		_ = json.Unmarshal(runRes.Body.Bytes(), &run)
		return run
	}
	access := func(run gen.RunSummary) gen.InternetAccess {
		t.Helper()
		getRes := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + run.RunId})
		var got gen.RunSummary
		if err := json.Unmarshal(getRes.Body.Bytes(), &got); err != nil || got.InternetAccess == nil || run.InternetAccess == nil || *run.InternetAccess != *got.InternetAccess {
			t.Fatalf("run internet access: created %v, read %v, %v", run.InternetAccess, got.InternetAccess, err)
		}
		return *got.InternetAccess
	}
	if got := access(createRun("default", nil, http.StatusCreated)); got != gen.InternetAccess("full") {
		t.Fatalf("a run without a choice has %q, want full", got)
	}
	if got := access(createRun("limited", "limited", http.StatusCreated)); got != gen.InternetAccess("limited") {
		t.Fatalf("a Limited run has %q", got)
	}
	createRun("unknown", "everything", http.StatusBadRequest)
}
