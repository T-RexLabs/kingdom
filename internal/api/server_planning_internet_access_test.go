package api

import (
	"encoding/json"
	"net/http"
	"testing"

	gen "kingdom/internal/apigen"
)

// A planner chat starts with Full Internet Access, and a PATCH changes it.
func TestPlanningSessionInternetAccess(t *testing.T) {
	handler, _ := newAPIServerForTest(t)
	created := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/planning-sessions", idempotencyKey: "net-create", body: map[string]any{"title": "Net"}})
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	var bundle struct {
		Session gen.PlanningSessionDetail `json:"session"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &bundle); err != nil || bundle.Session.InternetAccess != gen.InternetAccessFull {
		t.Fatalf("a new session's internet access = %q, %v", bundle.Session.InternetAccess, err)
	}
	path := "/api/v1/planning-sessions/" + bundle.Session.PlanningSessionId
	updated := performJSONRequest(t, handler, requestSpec{method: http.MethodPatch, path: path, idempotencyKey: "net-limited", body: map[string]any{"internet_access": "limited"}})
	var detail gen.PlanningSessionDetail
	if updated.Code != http.StatusOK || json.Unmarshal(updated.Body.Bytes(), &detail) != nil || detail.InternetAccess != gen.InternetAccessLimited {
		t.Fatalf("update=%d %s", updated.Code, updated.Body.String())
	}
	if refused := performJSONRequest(t, handler, requestSpec{method: http.MethodPatch, path: path, idempotencyKey: "net-bad", body: map[string]any{"internet_access": "everything"}}); refused.Code != http.StatusBadRequest {
		t.Fatalf("an unknown level answered %d", refused.Code)
	}
}
