package api

import (
	"encoding/json"
	"net/http"
	"testing"

	gen "kingdom/internal/apigen"
)

func TestFixedPlanningModelPreservesCreateAndRejectsOverrides(t *testing.T) {
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{FixedPlanningModel: "fixture-model"})
	path := "/api/v1/planning-sessions"
	created := performJSONRequest(t, handler, requestSpec{
		method: http.MethodPost, path: path, idempotencyKey: "fixed-model-create",
		body: map[string]any{"model_selection": map[string]any{"model": "execution/model", "thinking_effort": "medium"}},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	var response struct {
		Session gen.PlanningSessionDetail `json:"session"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	selection := response.Session.ModelSelection
	if selection.Model != "fixture-model" || selection.ThinkingEffort != nil {
		t.Fatalf("created model selection = %#v", selection)
	}
	for _, scenario := range []struct {
		name      string
		selection map[string]any
	}{
		{"model", map[string]any{"model": "execution/model"}},
		{"effort", map[string]any{"model": "fixture-model", "thinking_effort": "medium"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			updated := performJSONRequest(t, handler, requestSpec{
				method: http.MethodPatch, path: path + "/" + response.Session.PlanningSessionId, idempotencyKey: "fixed-model-" + scenario.name,
				body: map[string]any{"model_selection": scenario.selection},
			})
			if updated.Code != http.StatusBadRequest {
				t.Fatalf("update = %d %s", updated.Code, updated.Body.String())
			}
		})
	}
}
