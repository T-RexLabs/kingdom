package api

import (
	"encoding/json"
	"net/http"
	"testing"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/workflow"
	"kingdom/internal/providers/provider"
)

func TestRexyWorkflowAPICreatesOwnedRunWithoutOpenCode(t *testing.T) {
	const model = "fixture-model"
	catalog := NewFixedProviderModelCatalog([]provider.Model{{ID: model, ProviderID: "openai"}})
	handler, db := newAPIServerForTestWithConfig(t, ServerConfig{
		ProviderEngine:       "rexy",
		FixedPlanningModel:   model,
		ProviderModelCatalog: catalog,
	})
	models := performJSONRequest(t, handler, requestSpec{
		method: http.MethodGet,
		path:   "/api/v1/provider/models",
	})
	if models.Code != http.StatusOK {
		t.Fatalf("list models = %d: %s", models.Code, models.Body.String())
	}
	var listing gen.ProviderModelsResponse
	if err := json.Unmarshal(models.Body.Bytes(), &listing); err != nil {
		t.Fatalf("decode model listing: %v", err)
	}
	items := listing.Items
	if listing.CatalogStatus != gen.ProviderModelsResponseCatalogStatusFresh || len(items) != 1 || items[0].Id != "openai/"+model || len(items[0].ThinkingEffortOptions) != 0 {
		t.Fatalf("unexpected Rexy model listing: %+v", listing)
	}
	workOrderID := seedWorkOrder(t, handler)
	seedWorkflow(t, handler, workflow.DefaultWorkflowID)
	response := performJSONRequest(t, handler, requestSpec{
		method: http.MethodPost,
		path:   "/api/v1/runs",
		body: map[string]any{
			"work_order_id": workOrderID,
			"publish_mode":  "direct",
			"model_selection": map[string]any{
				"global": map[string]any{"model": items[0].Id},
			},
		},
		idempotencyKey: "idem-rexy-workflow-run",
	})
	if response.Code != http.StatusCreated {
		t.Fatalf("create run = %d: %s", response.Code, response.Body.String())
	}
	var run struct {
		ID string `json:"run_id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	var engine, advisor, selectionJSON string
	var allConsultations bool
	err := db.QueryRow(`SELECT backend_engine, rexy_advisor_model, rexy_all_bundled_consultations, model_selection_json
		FROM workflow_runs WHERE run_id = ?`, run.ID).Scan(&engine, &advisor, &allConsultations, &selectionJSON)
	if err != nil || engine != "rexy" || advisor != "" || allConsultations {
		t.Fatalf("engine=%q pilot model=%q all consultations=%t err=%v", engine, advisor, allConsultations, err)
	}
	selection, err := decodeRunModelSelection(selectionJSON)
	if err != nil || selection == nil || selection.Global.Model != items[0].Id || selection.Global.ThinkingEffort != nil {
		t.Fatalf("unexpected persisted model selection %q (%v)", selectionJSON, err)
	}
}
