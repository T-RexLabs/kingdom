package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"kingdom/internal/core/workflow"
)

func TestServerCreateRunPinsRexyAdvisorSettings(t *testing.T) {
	for _, scenario := range []struct {
		name, model string
		all         bool
	}{
		{name: "default OpenCode"},
		{name: "explicit Rexy advisor", model: "rexy-advisor-model"},
		{name: "all bundled consultations", model: "rexy-advisor-model", all: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			handler, db := newAPIServerForTestWithConfig(t, ServerConfig{
				ProjectRoot:                 repoRootForAPITests(t),
				RexyAdvisorModel:            scenario.model,
				RexyAllBundledConsultations: scenario.all,
			})
			workOrderID := seedWorkOrder(t, handler)
			seedWorkflow(t, handler, workflow.DefaultWorkflowID)
			response := performJSONRequest(t, handler, requestSpec{
				method: http.MethodPost,
				path:   "/api/v1/runs",
				body: map[string]any{
					"work_order_id":   workOrderID,
					"publish_mode":    "direct",
					"model_selection": defaultTestRunModelSelectionBody(),
				},
				idempotencyKey: "idem-rexy-advisor-run",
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
			var backend, model string
			var all bool
			err := db.QueryRow(`SELECT backend_engine, rexy_advisor_model, rexy_all_bundled_consultations FROM workflow_runs WHERE run_id = ?`, run.ID).Scan(&backend, &model, &all)
			if err != nil || backend != "opencode" || model != scenario.model || all != scenario.all {
				t.Fatalf("backend=%q advisor model=%q all=%t, want model=%q all=%t: %v", backend, model, all, scenario.model, scenario.all, err)
			}
			_, err = db.Exec(`UPDATE workflow_runs SET rexy_advisor_model = 'changed' WHERE run_id = ?`, run.ID)
			if err == nil || !strings.Contains(err.Error(), "advisor model is immutable") {
				t.Fatalf("changing the persisted advisor model: %v", err)
			}
			_, err = db.Exec(`UPDATE workflow_runs SET rexy_all_bundled_consultations = 1 - rexy_all_bundled_consultations WHERE run_id = ?`, run.ID)
			if err == nil || !strings.Contains(err.Error(), "consultation scope is immutable") {
				t.Fatalf("changing the persisted consultation scope: %v", err)
			}
		})
	}
}
