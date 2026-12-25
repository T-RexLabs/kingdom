package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"kingdom/internal/core/workflow"
)

func TestServerCreateRunPinsRexyAdvisorModel(t *testing.T) {
	for _, scenario := range []struct{ name, model string }{
		{name: "default OpenCode"},
		{name: "explicit Rexy advisor", model: "rexy-advisor-model"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			handler, db := newAPIServerForTestWithConfig(t, ServerConfig{
				ProjectRoot: repoRootForAPITests(t), RexyAdvisorModel: scenario.model,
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
			err := db.QueryRow(`SELECT backend_engine, rexy_advisor_model FROM workflow_runs WHERE run_id = ?`, run.ID).Scan(&backend, &model)
			if err != nil || backend != "opencode" || model != scenario.model {
				t.Fatalf("backend=%q advisor model=%q want %q err=%v", backend, model, scenario.model, err)
			}
			_, err = db.Exec(`UPDATE workflow_runs SET rexy_advisor_model = 'changed' WHERE run_id = ?`, run.ID)
			if err == nil || !strings.Contains(err.Error(), "advisor model is immutable") {
				t.Fatalf("changing the persisted advisor model: %v", err)
			}
		})
	}
}
