package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
)

// seedSettledAnswer records a successful settled answer of a workflow step
// with the structured payload Kingdom read from it.
func seedSettledAnswer(t *testing.T, db *sql.DB, runID, nodeID, nodeClass, role, structured, committedAt string) {
	t.Helper()
	seedSettledAnswerInState(t, db, runID, nodeID, nodeClass, role, structured, committedAt, "committed_success")
}

// seedSettledAnswerInState records a settled answer whose attempt ended in
// state: committed_failure for a validation that asked for rework.
func seedSettledAnswerInState(t *testing.T, db *sql.DB, runID, nodeID, nodeClass, role, structured, committedAt, attemptState string) {
	t.Helper()
	id := runID + ":" + nodeID
	mustExecSQL(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) SELECT ?, workflow_definition_id, ?, ?, ?, ? FROM workflow_runs WHERE run_id = ?`, "wn-"+id, nodeID, role, nodeClass, committedAt, runID)
	mustExecSQL(t, db, `INSERT OR IGNORE INTO agents (agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES (?,?,'idle',0,?,?)`, "agent-"+role, role, committedAt, committedAt)
	mustExecSQL(t, db, `INSERT INTO node_runs (node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id,row_version) VALUES (?,?,?,1,1,'succeeded',?,?,1)`, id, runID, nodeID, role, "agent-"+role)
	mustExecSQL(t, db, `INSERT INTO attempt_executions (attempt_id,run_id,node_run_id,state,execution_mode,completion_mode,committed_at,created_at,updated_at) VALUES (?,?,?,?,'provider_backed','server_response',?,?,?)`, id, runID, id, attemptState, committedAt, committedAt, committedAt)
	mustExecSQL(t, db, `INSERT INTO provider_invocations (provider_invocation_id,attempt_id,run_id,node_run_id,invocation_state,completion_mode,created_at,updated_at) VALUES (?,?,?,?,'settled_success','server_response',?,?)`, "inv-"+id, id, runID, id, committedAt, committedAt)
	mustExecSQL(t, db, `INSERT INTO provider_completion_evidence (evidence_id,provider_invocation_id,attempt_id,run_id,node_run_id,evidence_kind,payload_json,created_at) VALUES (?,?,?,?,?,'stream_observation','{}',?)`, "evidence-"+id, "inv-"+id, id, runID, id, committedAt)
	mustExecSQL(t, db, `INSERT INTO provider_completion_settlements (settlement_id,provider_invocation_id,attempt_id,run_id,node_run_id,outcome,primary_evidence_id,structured_payload_json,settled_at,created_at) VALUES (?,?,?,?,?,'success',?,?,?,?)`, "settlement-"+id, "inv-"+id, id, runID, id, "evidence-"+id, structured, committedAt, committedAt)
	mustExecSQL(t, db, `UPDATE attempt_executions SET canonical_settlement_id=? WHERE attempt_id=?`, "settlement-"+id, id)
}

type openItemsResponse struct {
	OpenItemCount int `json:"open_item_count"`
	OpenItems     struct {
		Summarized bool `json:"summarized"`
		Items      []struct {
			Text     string `json:"text"`
			RaisedBy []struct {
				NodeID       string `json:"node_id"`
				RequiredRole string `json:"required_role"`
			} `json:"raised_by"`
		} `json:"items"`
	} `json:"open_items"`
}

func getRunOpenItems(t *testing.T, handler http.Handler, runID string) openItemsResponse {
	t.Helper()
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID})
	if res.Code != http.StatusOK {
		t.Fatalf("status %d: %s", res.Code, res.Body.String())
	}
	var got openItemsResponse
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRunShowsNoOpenItemsWhenNoneWereRaised(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	seedSettledAnswer(t, db, runID, "plan_drafting", "plan_drafting", "plan-author", `{}`, "2026-04-30T12:01:00Z")
	got := getRunOpenItems(t, handler, runID)
	if got.OpenItemCount != 0 || len(got.OpenItems.Items) != 0 || got.OpenItems.Summarized {
		t.Fatalf("open items = %+v", got)
	}
}

func TestRunShowsRaisedOpenItemsUntilTheyAreSummarized(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	seedSettledAnswer(t, db, runID, "plan_drafting", "plan_drafting", "plan-author", `{"open_items":["The director must approve the limits.","Confirm the currency."]}`, "2026-04-30T12:01:00Z")
	seedSettledAnswer(t, db, runID, "quality_validation", "validation_gates", "qa-validator", `{"open_items":["Director approval is still needed."]}`, "2026-04-30T12:05:00Z")

	raised := getRunOpenItems(t, handler, runID)
	if raised.OpenItems.Summarized || raised.OpenItemCount != 3 || raised.OpenItems.Items[2].RaisedBy[0].RequiredRole != "qa-validator" {
		t.Fatalf("raised items = %+v", raised)
	}

	seedSettledAnswer(t, db, runID, "open_items", "open_items", "coordinator", `{"open_items":[{"text":"Approve lodging $200 per night.","covers":["plan_drafting-1","quality_validation-1"]}]}`, "2026-04-30T12:06:00Z")
	summarized := getRunOpenItems(t, handler, runID)
	if !summarized.OpenItems.Summarized || summarized.OpenItemCount != 2 {
		t.Fatalf("summarized items = %+v", summarized)
	}
	first := summarized.OpenItems.Items[0]
	if first.Text != "Approve lodging $200 per night." || len(first.RaisedBy) != 2 || first.RaisedBy[0].NodeID != "plan_drafting" || first.RaisedBy[1].NodeID != "quality_validation" {
		t.Fatalf("merged item = %+v", first)
	}
	if uncovered := summarized.OpenItems.Items[1]; uncovered.Text != "Confirm the currency." {
		t.Fatalf("uncovered raised item was lost: %+v", summarized.OpenItems.Items)
	}

	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs"})
	var list struct {
		Items []struct {
			RunID         string `json:"run_id"`
			OpenItemCount int    `json:"open_item_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].OpenItemCount != 2 {
		t.Fatalf("runs list = %+v", list.Items)
	}
}

func TestRunKeepsOpenItemsFromAValidationThatAskedForRework(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	seedSettledAnswerInState(t, db, runID, "quality_validation", "validation_gates", "qa-validator", `{"verdict":"REWORK","open_items":["The director must approve the limits."]}`, "2026-04-30T12:03:00Z", "committed_failure")
	got := getRunOpenItems(t, handler, runID)
	if got.OpenItemCount != 1 || got.OpenItems.Items[0].Text != "The director must approve the limits." {
		t.Fatalf("open items = %+v", got)
	}
}
