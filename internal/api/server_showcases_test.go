package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	gen "kingdom/internal/apigen"
)

const showcaseTestStamp = "2026-12-26T12:00:00Z"

func execShowcaseSeed(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
}

// seedShowcaseVersion stores a version as showcase_publish does, on a grant of
// the binding.
func seedShowcaseVersion(t *testing.T, db *sql.DB, binding, showcaseID, grant string, version int, role, attempt, html string) string {
	t.Helper()
	digest := strings.Repeat(string("0123456789abcdef"[version]), 64)
	roleValue, attemptValue := "NULL", "NULL"
	if role != "" {
		roleValue, attemptValue = "'"+role+"'", "'"+attempt+"'"
	}
	execShowcaseSeed(t, db,
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,started,completed_at,created_at) VALUES('`+grant+`','`+binding+`','msg_1','`+grant+`','showcase_publish','{}','`+digest+`',0,'completed',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO showcase_versions(showcase_id,version,grant_id,role_id,attempt_id,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('`+showcaseID+`',`+strconv.Itoa(version)+`,'`+grant+`',`+roleValue+`,`+attemptValue+`,'msg_1','`+grant+`','`+digest+`',`+strconv.Itoa(len(html))+`,'`+showcaseTestStamp+`','`+html+`')`,
	)
	return digest
}

func listShowcases(t *testing.T, handler http.Handler, path string) (int, gen.ShowcaseListResponse, string) {
	t.Helper()
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: path})
	var list gen.ShowcaseListResponse
	if res.Code == http.StatusOK {
		if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
	}
	return res.Code, list, res.Body.String()
}

func TestRunShowcasesListEveryVersionWithItsContentAddress(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	if code, list, body := listShowcases(t, handler, "/api/v1/runs/"+runID+"/showcases"); code != http.StatusOK || list.Showcases == nil || len(list.Showcases) != 0 || body != "{\"showcases\":[]}\n" {
		t.Fatalf("empty run = %d %s", code, body)
	}
	execShowcaseSeed(t, db,
		`INSERT OR IGNORE INTO roles(role_id,display_name,can_spawn,created_at) VALUES('builder','Builder',0,'`+showcaseTestStamp+`')`,
		`INSERT OR IGNORE INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent-show','builder','busy',0,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES('node-show','`+runID+`','build-show',1,1,'running','builder','agent-show')`,
		`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,lease_owner,lease_version,lease_expires_at,provider_session_id,created_at,updated_at) VALUES('attempt-show','`+runID+`','node-show','running','server_response','worker',1,'`+showcaseTestStamp+`','session-show','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_invocations(provider_invocation_id,attempt_id,run_id,node_run_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('inv-show','attempt-show','`+runID+`','node-show','conversation','session-show','open','server_response','`+showcaseTestStamp+`','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_requests(binding_id,run_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding-show','inv-show','instance','generation','/project','session-show','profile','request','conversation','worker',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO showcases(showcase_id,run_id,title,created_at) VALUES('shc_flow','`+runID+`','Login flow','`+showcaseTestStamp+`')`,
		`INSERT INTO showcases(showcase_id,run_id,title,created_at) VALUES('shc_board','`+runID+`','Dashboard','`+showcaseTestStamp+`')`,
	)
	first := seedShowcaseVersion(t, db, "binding-show", "shc_flow", "grant_1", 1, "builder", "attempt-show", "<p>one</p>")
	second := seedShowcaseVersion(t, db, "binding-show", "shc_flow", "grant_2", 2, "builder", "attempt-show", "<p>two!</p>")
	seedShowcaseVersion(t, db, "binding-show", "shc_board", "grant_3", 1, "builder", "attempt-show", "<p>board</p>")

	code, list, body := listShowcases(t, handler, "/api/v1/runs/"+runID+"/showcases")
	if code != http.StatusOK || len(list.Showcases) != 2 {
		t.Fatalf("list = %d %s", code, body)
	}
	flow := list.Showcases[0]
	if flow.Id != "shc_flow" || flow.Title != "Login flow" || len(flow.Versions) != 2 || list.Showcases[1].Id != "shc_board" {
		t.Fatalf("showcases = %+v", list.Showcases)
	}
	v1, v2 := flow.Versions[0], flow.Versions[1]
	if v1.Version != 1 || v2.Version != 2 || v1.Sha256 != first || v2.Sha256 != second || v2.SizeBytes != len("<p>two!</p>") {
		t.Fatalf("versions = %+v", flow.Versions)
	}
	if v2.Url != apiTestShowcaseOrigin+"/showcases/shc_flow/"+second {
		t.Fatalf("url = %q", v2.Url)
	}
	if v2.Role == nil || *v2.Role != "builder" || v2.AttemptId == nil || *v2.AttemptId != "attempt-show" || v2.MessageId != "msg_1" || v2.CallId != "grant_2" || v2.SourceRunId != nil {
		t.Fatalf("version provenance = %+v", v2)
	}

	if code, _, _ := listShowcases(t, handler, "/api/v1/runs/run-missing/showcases"); code != http.StatusNotFound {
		t.Fatalf("unknown run = %d", code)
	}
}

func TestPlanningSessionShowcasesHaveNoRunProvenance(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	execShowcaseSeed(t, db,
		`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session-show','Plan','custom','active','processing','/project','{}','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,lease_owner,lease_version,lease_expires_at,created_at) VALUES('operation-show','0b6a2f3e-6c1d-4e8a-9f20-5d7c1e4b8a91','session-show','reply','running','{}','worker',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_provider_invocations(planning_provider_invocation_id,planning_operation_id,planning_session_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('pinv-show','operation-show','session-show','conversation','provider-session','open','server_response','`+showcaseTestStamp+`','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_requests(binding_id,planning_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding-plan','pinv-show','instance','generation','/project','provider-session','profile','request','conversation','worker',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO showcases(showcase_id,planning_session_id,title,created_at) VALUES('shc_mock','session-show','Mockup','`+showcaseTestStamp+`')`,
	)
	digest := seedShowcaseVersion(t, db, "binding-plan", "shc_mock", "grant_plan", 1, "", "", "<p>mock</p>")
	code, list, body := listShowcases(t, handler, "/api/v1/planning-sessions/session-show/showcases")
	if code != http.StatusOK || len(list.Showcases) != 1 || len(list.Showcases[0].Versions) != 1 {
		t.Fatalf("list = %d %s", code, body)
	}
	version := list.Showcases[0].Versions[0]
	if version.Url != apiTestShowcaseOrigin+"/showcases/shc_mock/"+digest || version.Role != nil || version.AttemptId != nil || version.SourceRunId == nil || version.SourceRunId.String() != "0b6a2f3e-6c1d-4e8a-9f20-5d7c1e4b8a91" {
		t.Fatalf("version = %+v", version)
	}
	if strings.Contains(body, `"role"`) || strings.Contains(body, `"attempt_id"`) {
		t.Fatalf("a planning version carries run provenance: %s", body)
	}
	if code, _, _ := listShowcases(t, handler, "/api/v1/planning-sessions/session-missing/showcases"); code != http.StatusNotFound {
		t.Fatalf("unknown session = %d", code)
	}
}

// A run starts with a copy of each showcase its work order kept from
// planning, marked as such and named by no step.
func TestARunStartsWithItsWorkOrdersPlanningShowcases(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	seedRunViaAPI(t, handler)
	created := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/work-orders", body: map[string]any{"work_order_title": "Planned", "work_order_text": "Build it."}, idempotencyKey: "idem-kept-work-order"})
	var workOrder gen.CreateWorkOrderResult
	if err := json.Unmarshal(created.Body.Bytes(), &workOrder); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("work order = %d %s", created.Code, created.Body.String())
	}
	digest := strings.Repeat("f", 64)
	execShowcaseSeed(t, db,
		`INSERT INTO showcases(showcase_id,work_order_id,title,created_at) VALUES('shc_kept','`+workOrder.WorkOrderId+`','Mockup','`+showcaseTestStamp+`')`,
		`INSERT INTO showcase_versions(showcase_id,version,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('shc_kept',1,'msg_plan','call_plan','`+digest+`',3,'`+showcaseTestStamp+`','abc')`,
	)
	started := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs", body: map[string]any{"work_order_id": workOrder.WorkOrderId, "publish_mode": "direct", "model_selection": defaultTestRunModelSelectionBody()}, idempotencyKey: "idem-kept-run"})
	var run struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(started.Body.Bytes(), &run); err != nil || started.Code != http.StatusCreated {
		t.Fatalf("run = %d %s", started.Code, started.Body.String())
	}
	code, list, body := listShowcases(t, handler, "/api/v1/runs/"+run.RunID+"/showcases")
	if code != http.StatusOK || len(list.Showcases) != 1 || list.Showcases[0].Title != "Mockup" || list.Showcases[0].Id == "shc_kept" {
		t.Fatalf("run showcases = %d %s", code, body)
	}
	kept := list.Showcases[0].Versions
	if len(kept) != 1 || kept[0].Version != 1 || kept[0].Sha256 != digest || kept[0].FromPlanning == nil || !*kept[0].FromPlanning || kept[0].Role != nil || kept[0].CallId != "call_plan" {
		t.Fatalf("kept version = %s", body)
	}
}
