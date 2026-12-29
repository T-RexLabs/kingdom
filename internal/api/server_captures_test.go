package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/captures"
)

// A run's screenshots are listed with the API path of each PNG, which is
// served as an immutable image to the run it belongs to only.
func TestRunCapturesListAndServeTheirImages(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/captures"})
	if res.Code != http.StatusOK || res.Body.String() != "{\"captures\":[]}\n" {
		t.Fatalf("empty run = %d %s", res.Code, res.Body.String())
	}
	execShowcaseSeed(t, db,
		`INSERT OR IGNORE INTO roles(role_id,display_name,can_spawn,created_at) VALUES('builder','Builder',0,'`+showcaseTestStamp+`')`,
		`INSERT OR IGNORE INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent-shot','builder','busy',0,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES('node-shot','`+runID+`','build-shot',1,1,'running','builder','agent-shot')`,
		`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,lease_owner,lease_version,lease_expires_at,provider_session_id,created_at,updated_at) VALUES('attempt-shot','`+runID+`','node-shot','running','server_response','worker',1,'`+showcaseTestStamp+`','session-shot','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_invocations(provider_invocation_id,attempt_id,run_id,node_run_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('inv-shot','attempt-shot','`+runID+`','node-shot','conversation','session-shot','open','server_response','`+showcaseTestStamp+`','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_requests(binding_id,run_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding-shot','inv-shot','instance','generation','/project','session-shot','profile','request','conversation','worker',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,started,completed_at,created_at) VALUES('grant-shot','binding-shot','msg_1','call-shot','page_screenshot','{}','`+strings.Repeat("a", 64)+`',0,'completed',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
	)
	image := []byte("\x89PNG\r\n\x1a\n a screenshot")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	kept, err := captures.Record(context.Background(), tx, captures.Shot{GrantID: "grant-shot", RunID: runID, AttemptID: "attempt-shot", MessageID: "msg_1", CallID: "call-shot", Address: "http://localhost:51182/about", Title: "About", Width: 1280, Height: 800, PNG: image}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	res = performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/captures"})
	var list gen.CaptureListResponse
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil || res.Code != http.StatusOK || len(list.Captures) != 1 {
		t.Fatalf("list = %d %s", res.Code, res.Body.String())
	}
	capture := list.Captures[0]
	if capture.Id != kept.ID || capture.CallId != "call-shot" || capture.AttemptId != "attempt-shot" || capture.Width != 1280 || capture.Address != "http://localhost:51182/about" || capture.Title != "About" || capture.Url != "/runs/"+runID+"/captures/"+kept.ID {
		t.Fatalf("capture = %+v", capture)
	}
	res = performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1" + capture.Url})
	if res.Code != http.StatusOK || res.Body.String() != string(image) || res.Header().Get("Content-Type") != "image/png" ||
		res.Header().Get("X-Content-Type-Options") != "nosniff" || res.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatalf("image = %d %q %v", res.Code, res.Body.String(), res.Header())
	}
	for _, path := range []string{"/api/v1/runs/run_other/captures/" + kept.ID, "/api/v1/runs/" + runID + "/captures/cap_missing", "/api/v1/runs/run_missing/captures"} {
		if res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: path}); res.Code != http.StatusNotFound {
			t.Fatalf("%s = %d %s", path, res.Code, res.Body.String())
		}
	}
}
