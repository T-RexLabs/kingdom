package api

import (
	"encoding/json"
	"net/http"
	"testing"

	gen "kingdom/internal/apigen"
)

// A run's network hosts are listed by attempt and tool call, with the entry
// that would allow a refused one.
func TestServerListsARunsNetworkHosts(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	execShowcaseSeed(t, db,
		`INSERT OR IGNORE INTO roles(role_id,display_name,can_spawn,created_at) VALUES('builder','Builder',0,'`+showcaseTestStamp+`')`,
		`INSERT OR IGNORE INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent-net','builder','busy',0,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES('node-net','`+runID+`','build-net',1,1,'running','builder','agent-net')`,
		`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,lease_owner,lease_version,lease_expires_at,provider_session_id,created_at,updated_at) VALUES('attempt-net','`+runID+`','node-net','running','server_response','worker',1,'`+showcaseTestStamp+`','session-net','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_invocations(provider_invocation_id,attempt_id,run_id,node_run_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('inv-net','attempt-net','`+runID+`','node-net','conversation','session-net','open','server_response','`+showcaseTestStamp+`','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_requests(binding_id,run_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding-net','inv-net','instance','generation','/project','session-net','profile','request','conversation','worker',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO network_hosts(binding_id,message_id,call_id,host,port,outcome,reason,allow_entry,requests) VALUES
			('binding-net','m','call-1','registry.npmjs.org',443,'reached','','',4),
			('binding-net','m','call-1','api.example.com',443,'refused','it isn''t in Allowed Hosts','api.example.com',1)`,
	)
	response := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/network"})
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	var list gen.NetworkHostList
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Hosts) != 2 || list.Hosts[0].CallId != "call-1" || list.Hosts[0].AttemptId == nil || *list.Hosts[0].AttemptId != "attempt-net" || list.Hosts[0].Host != "api.example.com" {
		t.Fatalf("hosts = %+v", list.Hosts)
	}
	if refused := list.Hosts[0]; refused.Outcome != gen.NetworkHostRefused || refused.AllowEntry != "api.example.com" || refused.Reason == "" {
		t.Fatalf("refused host = %+v", refused)
	}
	if response := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/missing/network"}); response.Code != http.StatusNotFound {
		t.Fatalf("a missing run answered %d", response.Code)
	}
}

// A planning session's planner's hosts are listed by call, without an
// attempt.
func TestServerListsAPlanningSessionsNetworkHosts(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	execShowcaseSeed(t, db,
		`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session-net','Plan','custom','active','processing','/project','{}','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,created_at) VALUES('turn-net','acp-net','session-net','reply','running','{}','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_provider_invocations(planning_provider_invocation_id,planning_operation_id,planning_session_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('inv-pnet','turn-net','session-net','conversation','session-pnet','open','server_response','`+showcaseTestStamp+`','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO provider_requests(binding_id,planning_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding-pnet','inv-pnet','instance','generation','/project','session-pnet','profile','request','conversation','worker',1,'`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO network_hosts(binding_id,message_id,call_id,host,port,outcome,reason,allow_entry,requests) VALUES('binding-pnet','m','call-web','sqlite.org',443,'reached','','',2)`,
	)
	response := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/planning-sessions/session-net/network"})
	var list gen.NetworkHostList
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &list) != nil {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	if len(list.Hosts) != 1 || list.Hosts[0].CallId != "call-web" || list.Hosts[0].AttemptId != nil || list.Hosts[0].Host != "sqlite.org" {
		t.Fatalf("hosts = %+v", list.Hosts)
	}
}
