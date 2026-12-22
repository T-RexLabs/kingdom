package orchestration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"kingdom/internal/core/workflow"
	"kingdom/internal/providers/opencode"
	"kingdom/internal/testutil/testdb"
)

// promptRecordingAdapter answers each call in turn and keeps the prompt it was
// sent.
type promptRecordingAdapter struct {
	mu      sync.Mutex
	outputs []string
	prompts []string
}

func (a *promptRecordingAdapter) Execute(ctx context.Context, req opencode.ExecuteRequest) (opencode.ExecuteResponse, error) {
	text := ""
	if req.OpenPrompt != nil {
		reader, err := req.OpenPrompt(ctx)
		if err != nil {
			return opencode.ExecuteResponse{}, err
		}
		raw, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			return opencode.ExecuteResponse{}, err
		}
		text = string(raw)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	index := len(a.prompts)
	a.prompts = append(a.prompts, text)
	if index < len(a.outputs) {
		return opencode.ExecuteResponse{OutputText: a.outputs[index]}, nil
	}
	return opencode.ExecuteResponse{}, nil
}

func (a *promptRecordingAdapter) sent() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.prompts...)
}

// openItemsWorkOrder is a person's text: its own Open Items heading reaches
// every agent unchanged.
const openItemsWorkOrder = "Write the travel policy.\n\n## Open Items\n- Keep the receipts rule from the leave policy."

// seedOpenItemsRun seeds work intake, a plan, the Open Items step, and
// completion, with autonomous approvals.
func seedOpenItemsRun(t *testing.T, db *sql.DB, runID string) {
	t.Helper()
	at := "2026-03-01T12:00:00Z"
	for _, role := range []string{"governance", "coordinator", "plan-author"} {
		mustExec(t, db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES (?, ?, 1, ?)`, role, role, at)
		mustExec(t, db, `INSERT INTO agents (agent_id, role_id, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES (?, ?, 'idle', NULL, 0, ?, ?)`, "agent_"+role, role, at, at)
	}
	mustExec(t, db, `INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('wo_open_items', 'Travel policy', ?, '{}', ?)`, openItemsWorkOrder, at)
	mustExec(t, db, `INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wfdef_open_items', 'open-items-flow', 'v1', '{}', ?)`, at)
	for i, node := range [][3]string{{"work_intake", "governance", "work_intake"}, {"plan_drafting", "plan-author", "plan_drafting"}, {"open_items", "coordinator", "open_items"}, {"completion", "governance", "completion"}} {
		mustExec(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES (?, 'wfdef_open_items', ?, ?, ?, ?)`, fmt.Sprintf("wn_oi_%d", i), node[0], node[1], node[2], at)
	}
	for i, edge := range [][3]string{{"work_intake", "plan_drafting", "success"}, {"plan_drafting", "open_items", "approved"}, {"open_items", "completion", "success"}} {
		mustExec(t, db, `INSERT INTO workflow_edges (workflow_edge_id, workflow_definition_id, from_node_id, to_node_id, on_condition, created_at) VALUES (?, 'wfdef_open_items', ?, ?, ?, ?)`, fmt.Sprintf("edge_oi_%d", i), edge[0], edge[1], edge[2], at)
	}
	mustExec(t, db, `INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES (?, NULL, 'wo_open_items', 'wfdef_open_items', 'pending', 'draft', 1, ?, ?)`, runID, at, at)
}

func runOpenItemsFlow(t *testing.T, runID string, outputs ...string) (*sql.DB, *promptRecordingAdapter) {
	t.Helper()
	db := testdb.Open(t)
	seedOpenItemsRun(t, db, runID)
	adapter := &promptRecordingAdapter{outputs: outputs}
	rt, err := newMemoryRuntime(t, Config{DB: db, Paths: DefaultBootstrapPaths(repoRoot(t)), Provider: fixtureProvider(db, adapter), GovernanceMode: "autonomous", DispatchInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start runtime: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		if err := rt.Close(); err != nil {
			t.Errorf("close runtime: %v", err)
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		status := queryRunStatus(t, db, runID)
		if status == "succeeded" || status == "failed" {
			return db, adapter
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish: %s\n%s", status, openItemsRunState(db, runID))
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// openItemsRunState describes a run that did not finish: each step's status
// and the latest events.
func openItemsRunState(db *sql.DB, runID string) string {
	var b strings.Builder
	rows, err := db.Query(`SELECT node_id, attempt, node_status FROM node_runs WHERE run_id = ? ORDER BY rowid`, runID)
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	for rows.Next() {
		var nodeID, status string
		var attempt int
		_ = rows.Scan(&nodeID, &attempt, &status)
		fmt.Fprintf(&b, "%s#%d %s\n", nodeID, attempt, status)
	}
	events, err := db.Query(`SELECT event_type, COALESCE(attempt_id, ''), substr(COALESCE(payload_json, ''), 1, 400) FROM events WHERE run_id = ? ORDER BY rowid DESC LIMIT 12`, runID)
	if err != nil {
		return b.String() + err.Error()
	}
	defer events.Close()
	for events.Next() {
		var kind, attemptID, payload string
		_ = events.Scan(&kind, &attemptID, &payload)
		fmt.Fprintf(&b, "event %s %s %s\n", kind, attemptID, payload)
	}
	return b.String()
}

func openItemsNode(t *testing.T, db *sql.DB, runID string) (status, reasonCode string) {
	t.Helper()
	if err := db.QueryRow(`SELECT nr.node_status, COALESCE(ae.failure_code, '')
		FROM node_runs nr LEFT JOIN attempt_executions ae ON ae.node_run_id = nr.node_run_id
		WHERE nr.run_id = ? AND nr.node_id = 'open_items' ORDER BY nr.attempt DESC LIMIT 1`, runID).Scan(&status, &reasonCode); err != nil {
		t.Fatalf("query open items node: %v", err)
	}
	return status, reasonCode
}

func TestOpenItemsStepIsSettledWithoutAModelCallWhenNothingWasRaised(t *testing.T) {
	db, adapter := runOpenItemsFlow(t, "run_oi_none", "## Plan\n- Draft the policy.")
	if status := queryRunStatus(t, db, "run_oi_none"); status != "succeeded" {
		t.Fatalf("run %s", status)
	}
	if calls := len(adapter.sent()); calls != 1 {
		t.Fatalf("expected only the plan to call the model, got %d calls", calls)
	}
	var reason string
	if err := db.QueryRow(`SELECT reason_code FROM events WHERE run_id = 'run_oi_none' AND attempt_id = 'run_oi_none:open_items:1' AND event_type = 'attempt.succeeded'`).Scan(&reason); err != nil {
		t.Fatalf("query open items settlement: %v", err)
	}
	if reason != workflow.ReasonCodeNoOpenItemsRaised {
		t.Fatalf("open items settled with %q", reason)
	}
}

func TestOpenItemsStepSummarizesTheRaisedItems(t *testing.T) {
	plan := "## Plan\n- Draft the policy with lodging $200 per night.\n\n## Open Items\n- The studio director must approve the limits."
	summary := "## Open Items\n- Approve lodging $200 per night before the policy takes effect. [plan_drafting-1]"
	db, adapter := runOpenItemsFlow(t, "run_oi_some", plan, summary)
	if status := queryRunStatus(t, db, "run_oi_some"); status != "succeeded" {
		t.Fatalf("run %s", status)
	}
	prompts := adapter.sent()
	if len(prompts) != 2 {
		t.Fatalf("expected the plan and the Open Items step to call the model, got %d calls", len(prompts))
	}
	for _, want := range []string{"Raised Open Items:", "- [plan_drafting-1] The studio director must approve the limits.", "Approved Plan:", openItemsWorkOrder} {
		if !strings.Contains(prompts[1], want) {
			t.Fatalf("Open Items prompt lacks %q:\n%s", want, prompts[1])
		}
	}
	if approved := prompts[1][strings.Index(prompts[1], "Approved Plan:"):strings.Index(prompts[1], "Raised Open Items:")]; strings.Contains(approved, "## Open Items") {
		t.Fatalf("the forwarded plan kept its Open Items section:\n%s", approved)
	}
	var structured string
	if err := db.QueryRow(`SELECT pcs.structured_payload_json FROM attempt_executions ae JOIN provider_completion_settlements pcs ON pcs.settlement_id = ae.canonical_settlement_id WHERE ae.attempt_id = 'run_oi_some:open_items:1'`).Scan(&structured); err != nil {
		t.Fatalf("query summary: %v", err)
	}
	var payload struct {
		OpenItems []struct {
			Text   string   `json:"text"`
			Covers []string `json:"covers"`
		} `json:"open_items"`
	}
	if err := json.Unmarshal([]byte(structured), &payload); err != nil || len(payload.OpenItems) != 1 || payload.OpenItems[0].Covers[0] != "plan_drafting-1" {
		t.Fatalf("stored summary %s (%v)", structured, err)
	}
}

func TestOpenItemsStepFailureDoesNotFailTheRun(t *testing.T) {
	plan := "## Plan\n- Draft the policy.\n\n## Open Items\n- The studio director must approve the limits."
	db, _ := runOpenItemsFlow(t, "run_oi_failed", plan, "")
	if status := queryRunStatus(t, db, "run_oi_failed"); status != "succeeded" {
		t.Fatalf("run %s; the Open Items step must not decide the run", status)
	}
	if status, _ := openItemsNode(t, db, "run_oi_failed"); status != "failed" {
		t.Fatalf("open items node %s; its failure must stay visible", status)
	}
}
