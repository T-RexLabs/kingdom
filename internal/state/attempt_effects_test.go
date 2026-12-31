package state

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/retryengine"
)

// onNode moves the fixture's attempt onto a node of the given class.
func onNode(t *testing.T, db *sql.DB, nodeID, nodeClass string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_`+nodeID+`', 'wfdef_1', '`+nodeID+`', 'governance', '`+nodeClass+`', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `UPDATE node_runs SET node_id='`+nodeID+`' WHERE node_run_id='nr_1'`)
}

// worksInRunFolder makes the seeded work_intake node one whose attempts work in
// the run's own folder, so that what they write lasts.
func worksInRunFolder(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `UPDATE workflow_nodes SET node_class = 'delegated_execution' WHERE node_id = 'work_intake'`)
}

// An attempt changed something only when Kingdom granted it a write or a
// command that started. Reading or searching, or a grant aborted before its
// tool ran, changes nothing.
func TestAttemptChangedSomethingReadsKingdomsOwnGrants(t *testing.T) {
	grant := func(id, tool, outcome string) string {
		receipt := `'completed',1,created_at`
		if outcome == "aborted" {
			receipt = `'aborted',0,created_at`
		}
		changes := "0"
		if registered, _ := agenttools.Lookup(tool); registered.ChangesWorkspace {
			changes = "1"
		}
		return `INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,started,completed_at,created_at) SELECT '` + id + `',binding_id,'message','` + id + `','` + tool + `','{}','` + strings.Repeat("c", 64) + `',` + changes + `,` + receipt + `,created_at FROM provider_requests`
	}
	command := func(aborted bool) string {
		abortedAt := "NULL"
		if aborted {
			abortedAt = "created_at"
		}
		return `INSERT INTO provider_command_calls(claim_id,binding_id,message_id,call_id,tool,input_json,identity_digest,command_ordinal,aborted_at,created_at) SELECT 'claim',binding_id,'message','command','shell','{}','` + strings.Repeat("b", 64) + `',1,` + abortedAt + `,created_at FROM provider_requests`
	}
	for _, tc := range []struct {
		name    string
		seed    []string
		changed bool
	}{
		{name: "no tools"},
		{name: "reads and searches", seed: []string{grant("read", "read", "completed"), grant("glob", "glob", "completed"), grant("grep", "grep", "completed")}},
		{name: "a patch", seed: []string{grant("read", "read", "completed"), grant("patch", "patch", "completed")}, changed: true},
		{name: "a write aborted before it started", seed: []string{grant("write", "write", "aborted")}},
		{name: "a command", seed: []string{command(false)}, changed: true},
		{name: "a command aborted before it started", seed: []string{command(true)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, capture := resumeCheckpointFixture(t)
			onNode(t, db, "implementation", "delegated_execution")
			for _, statement := range tc.seed {
				mustExec(t, db, statement)
			}
			changed, err := NewTransitionService(db, nil).AttemptChangedSomething(context.Background(), capture.SourceAttemptID)
			if err != nil || changed != tc.changed {
				t.Fatalf("changed=%t err=%v, want %t", changed, err, tc.changed)
			}
		})
	}
}

// A reviewer's or validator's writes and commands land in a private copy that
// is discarded, so they leave nothing behind and do not stop a retry.
func TestAttemptInAPrivateCopyChangedNothing(t *testing.T) {
	for _, node := range []struct{ id, class string }{{"execution_review", "execution_review"}, {"quality_validation", "validation_gates"}} {
		t.Run(node.id, func(t *testing.T) {
			db, capture := resumeCheckpointFixture(t)
			onNode(t, db, node.id, node.class)
			mustExec(t, db, `INSERT INTO provider_command_calls(claim_id,binding_id,message_id,call_id,tool,input_json,identity_digest,command_ordinal,created_at) SELECT 'claim',binding_id,'message','command','shell','{}','`+strings.Repeat("b", 64)+`',1,created_at FROM provider_requests`)
			mustExec(t, db, `INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,started,completed_at,created_at) SELECT 'patch',binding_id,'message','patch','patch','{}','`+strings.Repeat("c", 64)+`',1,'completed',1,created_at,created_at FROM provider_requests`)
			changed, err := NewTransitionService(db, nil).AttemptChangedSomething(context.Background(), capture.SourceAttemptID)
			if err != nil || changed {
				t.Fatalf("changed=%t err=%v, want false", changed, err)
			}
		})
	}
}

func TestDecideWorkOrderRetryNeverRetriesAnAttemptThatChangedSomething(t *testing.T) {
	retry := retryengine.PlanResult{ShouldRetry: true, MaxRetries: 1}
	exhausted := retryengine.PlanResult{DeadLetter: true, MaxRetries: 1}
	for _, tc := range []struct {
		name      string
		plan      retryengine.PlanResult
		attempted int
		changed   bool
		kind      RetryDecisionKind
		index     int
	}{
		{name: "retryable and unchanged", plan: retry, kind: RetryDecisionRetry, index: 1},
		{name: "retryable but changed", plan: retry, changed: true, kind: RetryDecisionFailFast},
		{name: "exhausted and unchanged", plan: exhausted, attempted: 1, kind: RetryDecisionExhausted, index: 1},
		{name: "exhausted and changed", plan: exhausted, attempted: 1, changed: true, kind: RetryDecisionFailFast, index: 1},
		{name: "not retryable", plan: retryengine.PlanResult{}, kind: RetryDecisionFailFast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, index, text := DecideWorkOrderRetry(tc.plan, tc.attempted, tc.changed)
			if kind != tc.kind || index != tc.index || text == "" {
				t.Fatalf("decision=%s index=%d text=%q, want %s %d", kind, index, text, tc.kind, tc.index)
			}
			if tc.changed != strings.Contains(text, "changed files or run a command") {
				t.Fatalf("text=%q does not say whether the step changed something", text)
			}
		})
	}
}
