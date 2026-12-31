package orchestration

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"kingdom/internal/providers/opencode"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

// The UX review runs beside the review in one wave: the builder gets a single
// rework holding whatever either asked for, and validation starts only after
// both pass.
func TestUXReviewJoinsTheReviewWave(t *testing.T) {
	for _, tc := range []struct {
		name string
		// review and uxReview are the first-round answers; every later round
		// passes.
		review, uxReview string
		wantBuilds       int
		wantInRework     []string
	}{
		{
			name:       "both pass",
			review:     "VERDICT: PASS\nThe work does what was asked.",
			uxReview:   "VERDICT: PASS\nThe pages read clearly at every width.",
			wantBuilds: 1,
		},
		{
			name:         "only the UX review asks for rework",
			review:       "VERDICT: PASS\nThe work does what was asked.",
			uxReview:     "VERDICT: REWORK\nThe save button is hidden below the fold on a laptop.",
			wantBuilds:   2,
			wantInRework: []string{"The save button is hidden below the fold on a laptop."},
		},
		{
			name:         "both ask for rework",
			review:       "VERDICT: REWORK\nThe export the work order asked for is missing.",
			uxReview:     "VERDICT: REWORK\nThe empty list shows no hint of what to do first.",
			wantBuilds:   2,
			wantInRework: []string{"The export the work order asked for is missing.", "The empty list shows no hint of what to do first."},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Open(t)
			seedUXReviewFlowRun(t, db, 2)
			steps := map[string]scriptedExecutionStep{
				"run_ux_flow:execution_kickoff:1":  {output: "Kickoff confirmed."},
				"run_ux_flow:implementation:1":     {output: "Built the app."},
				"run_ux_flow:execution_review:1":   {output: tc.review},
				"run_ux_flow:ux_review:1":          {output: tc.uxReview},
				"run_ux_flow:implementation:2":     {output: "Fixed what the reviews asked for."},
				"run_ux_flow:execution_review:2":   {output: "VERDICT: PASS\nFixed."},
				"run_ux_flow:ux_review:2":          {output: "VERDICT: PASS\nFixed."},
				"run_ux_flow:quality_validation:1": {output: "VERDICT: PASS\nChecks are green."},
				"run_ux_flow:completion:1":         {output: "Closed."},
			}
			adapter := runUXReviewFlow(t, db, steps, "succeeded")

			if builds := countNodeAttempts(t, db, "run_ux_flow", "implementation"); builds != tc.wantBuilds {
				t.Fatalf("builder ran %d times, want %d", builds, tc.wantBuilds)
			}
			for _, nodeID := range []string{"execution_review", "ux_review"} {
				if got := countNodeAttempts(t, db, "run_ux_flow", nodeID); got != tc.wantBuilds {
					t.Fatalf("%s ran %d times, want one per build (%d)", nodeID, got, tc.wantBuilds)
				}
			}
			if got := countNodeAttempts(t, db, "run_ux_flow", "quality_validation"); got != 1 {
				t.Fatalf("validation ran %d times, want once after both reviews passed", got)
			}
			if tc.wantBuilds > 1 {
				rework := requestPrompt(t, adapter, "run_ux_flow:implementation:2")
				for _, finding := range tc.wantInRework {
					if !strings.Contains(rework, finding) {
						t.Fatalf("the rework does not carry %q:\n%s", finding, rework)
					}
				}
			}

			ux := requestFor(t, adapter, "run_ux_flow:ux_review:1")
			if ux.Agent != "ux-reviewer" || !strings.Contains(ux.System, "run commands in this attempt's private copy") || strings.Contains(ux.System, "cannot change it or run commands") {
				t.Fatalf("the UX review is not told it can run commands (agent %q):\n%s", ux.Agent, ux.System)
			}
			review := requestFor(t, adapter, "run_ux_flow:execution_review:1")
			if !strings.Contains(review.System, "cannot change it or run commands") {
				t.Fatalf("the review lost its read-only workspace text:\n%s", review.System)
			}
		})
	}
}

// When the UX review still asks for rework after its rounds, the run follows
// the existing limit rule: the review wave passes without running again.
func TestUXReviewFollowsTheReviewRoundLimit(t *testing.T) {
	db := testdb.Open(t)
	seedUXReviewFlowRun(t, db, 1)
	steps := map[string]scriptedExecutionStep{
		"run_ux_flow:execution_kickoff:1":  {output: "Kickoff confirmed."},
		"run_ux_flow:implementation:1":     {output: "Built the app."},
		"run_ux_flow:execution_review:1":   {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:ux_review:1":          {output: "VERDICT: REWORK\nThe filters overlap the table on a phone."},
		"run_ux_flow:implementation:2":     {output: "Moved the filters."},
		"run_ux_flow:execution_review:2":   {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:ux_review:2":          {output: "VERDICT: REWORK\nThe filters still overlap the table on a phone."},
		"run_ux_flow:quality_validation:1": {output: "VERDICT: PASS\nChecks are green."},
		"run_ux_flow:completion:1":         {output: "Closed."},
	}
	runUXReviewFlow(t, db, steps, "succeeded")
	if builds := countNodeAttempts(t, db, "run_ux_flow", "implementation"); builds != 2 {
		t.Fatalf("builder ran %d times, want 2 (one rework round)", builds)
	}
	if got := countNodeAttempts(t, db, "run_ux_flow", "quality_validation"); got != 1 {
		t.Fatalf("validation ran %d times, want once after the review limit", got)
	}
}

func runUXReviewFlow(t *testing.T, db *sql.DB, steps map[string]scriptedExecutionStep, wantStatus string) *scriptedExecutionAdapter {
	t.Helper()
	adapter := newScriptedExecutionAdapter(steps)
	rt, err := NewRuntime(Config{
		WorkspaceRoot:    t.TempDir(),
		DB:               db,
		Paths:            DefaultBootstrapPaths(repoRoot(t)),
		Provider:         fixtureProvider(db, adapter),
		GovernanceMode:   "autonomous",
		DispatchInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start runtime: %v", err)
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), testutil.HangTimeout)
		defer cancelClose()
		if err := rt.GracefulClose(closeCtx); err != nil {
			_ = rt.ForceClose()
			t.Fatalf("close runtime: %v", err)
		}
	}()
	awaitRunStatus(t, db, "run_ux_flow", 25*time.Millisecond, func(status string) error {
		if status != wantStatus {
			return fmt.Errorf("run status %s, want %s; %s", status, wantStatus, runtimeRunDiagnostic(rt, "run_ux_flow"))
		}
		return nil
	})
	return adapter
}

func countNodeAttempts(t *testing.T, db *sql.DB, runID, nodeID string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_runs WHERE run_id = ? AND node_id = ?`, runID, nodeID).Scan(&count); err != nil {
		t.Fatalf("count %s attempts: %v", nodeID, err)
	}
	return count
}

func requestFor(t *testing.T, adapter *scriptedExecutionAdapter, attemptID string) opencode.ExecuteRequest {
	t.Helper()
	adapter.mu.Lock()
	defer adapter.mu.Unlock()
	for _, req := range adapter.requests {
		if req.AttemptID == attemptID {
			return req
		}
	}
	t.Fatalf("no request for %s", attemptID)
	return opencode.ExecuteRequest{}
}

// requestPrompt is the text the attempt was sent: the new input when it
// continues a session, otherwise its whole prompt.
func requestPrompt(t *testing.T, adapter *scriptedExecutionAdapter, attemptID string) string {
	t.Helper()
	req := requestFor(t, adapter, attemptID)
	open := req.OpenPrompt
	if req.OpenContinuationPrompt != nil {
		open = req.OpenContinuationPrompt
	}
	reader, err := open(context.Background())
	if err != nil {
		t.Fatalf("open %s prompt: %v", attemptID, err)
	}
	defer reader.Close()
	text, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read %s prompt: %v", attemptID, err)
	}
	return string(text)
}

func seedUXReviewFlowRun(t *testing.T, db *sql.DB, reviewRounds int) {
	t.Helper()
	const at = "2026-03-01T12:00:00Z"
	for _, roleID := range []string{"governance", "plan-author", "builder", "reviewer", "ux-reviewer", "qa-validator"} {
		mustExec(t, db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES (?, ?, 0, ?)`, roleID, roleID, at)
	}
	mustExec(t, db, `UPDATE roles SET can_spawn = 1 WHERE role_id IN ('governance', 'plan-author')`)
	mustExec(t, db, `INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work_order_ux_flow', 'ux flow', 'build a small app', '{}', ?)`, at)
	mustExec(t, db, `INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wfdef_ux_flow', 'ux-flow', 'v1', '{"version":"v1","workflow_id":"ux-flow","nodes":[],"edges":[],"metadata":{}}', ?)`, at)
	for _, node := range [][3]string{
		{"execution_kickoff", "plan-author", "execution_kickoff"},
		{"implementation", "builder", "delegated_execution"},
		{"execution_review", "reviewer", "execution_review"},
		{"ux_review", "ux-reviewer", "execution_review"},
		{"quality_validation", "qa-validator", "validation_gates"},
		{"completion", "governance", "completion"},
	} {
		mustExec(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES (?, 'wfdef_ux_flow', ?, ?, ?, ?)`, "wn_ux_"+node[0], node[0], node[1], node[2], at)
	}
	for _, edge := range [][2]string{
		{"execution_kickoff", "implementation"},
		{"implementation", "execution_review"},
		{"implementation", "ux_review"},
		{"execution_review", "quality_validation"},
		{"ux_review", "quality_validation"},
		{"quality_validation", "completion"},
	} {
		mustExec(t, db, `INSERT INTO workflow_edges (workflow_edge_id, workflow_definition_id, from_node_id, to_node_id, on_condition, created_at) VALUES (?, 'wfdef_ux_flow', ?, ?, 'success', ?)`, "edge_ux_"+edge[0]+"_"+edge[1], edge[0], edge[1], at)
	}
	mustExec(t, db, `INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, max_execution_review_cycles, max_validation_rework_cycles, row_version, created_at, updated_at) VALUES ('run_ux_flow', NULL, 'work_order_ux_flow', 'wfdef_ux_flow', 'pending', 'approved', ?, 2, 1, ?, ?)`, reviewRounds, at, at)
}

// A review in a later round is shown what it asked for before and what the
// builder reported, and only its own findings: each review keeps its lens.
func TestReviewRoundsRememberWhatTheyAskedFor(t *testing.T) {
	db := testdb.Open(t)
	seedUXReviewFlowRun(t, db, 2)
	steps := map[string]scriptedExecutionStep{
		"run_ux_flow:execution_kickoff:1":  {output: "Kickoff confirmed."},
		"run_ux_flow:implementation:1":     {output: "Built the app."},
		"run_ux_flow:execution_review:1":   {output: "VERDICT: REWORK\nThe export the work order asked for is missing."},
		"run_ux_flow:ux_review:1":          {output: "VERDICT: REWORK\nThe empty list shows no hint of what to do first."},
		"run_ux_flow:implementation:2":     {output: "Added the export and an empty-list hint."},
		"run_ux_flow:execution_review:2":   {output: "VERDICT: PASS\nFixed."},
		"run_ux_flow:ux_review:2":          {output: "VERDICT: PASS\nFixed."},
		"run_ux_flow:quality_validation:1": {output: "VERDICT: PASS\nChecks are green."},
		"run_ux_flow:completion:1":         {output: "Closed."},
	}
	adapter := runUXReviewFlow(t, db, steps, "succeeded")

	if first := requestPrompt(t, adapter, "run_ux_flow:ux_review:1"); strings.Contains(first, "Earlier Rounds") || strings.Contains(first, "Builder's Report") {
		t.Fatalf("a first review has no earlier rounds:\n%s", first)
	}
	later := requestPrompt(t, adapter, "run_ux_flow:ux_review:2")
	for _, want := range []string{"Earlier Rounds", "Attempt 1", "The empty list shows no hint of what to do first.", "Builder's Report", "Added the export and an empty-list hint."} {
		if !strings.Contains(later, want) {
			t.Fatalf("the second UX review is not shown %q:\n%s", want, later)
		}
	}
	if strings.Contains(later, "The export the work order asked for is missing.") {
		t.Fatalf("the UX review is shown the other review's findings:\n%s", later)
	}
	if validation := requestPrompt(t, adapter, "run_ux_flow:quality_validation:1"); strings.Contains(validation, "Earlier Rounds") {
		t.Fatalf("a gate with no findings of its own has no earlier rounds:\n%s", validation)
	}
}

// Each earlier answer is labelled with the outcome the builder was told: a
// review that passed reads as passed, one that asked for rework as rework.
func TestEarlierAnswersCarryTheirOutcome(t *testing.T) {
	db := testdb.Open(t)
	seedUXReviewFlowRun(t, db, 2)
	adapter := runUXReviewFlow(t, db, map[string]scriptedExecutionStep{
		"run_ux_flow:execution_kickoff:1":  {output: "Kickoff confirmed."},
		"run_ux_flow:implementation:1":     {output: "Built the app."},
		"run_ux_flow:execution_review:1":   {output: "VERDICT: PASS\nThe work does what was asked."},
		"run_ux_flow:ux_review:1":          {output: "VERDICT: REWORK\nThe empty list shows no hint of what to do first."},
		"run_ux_flow:implementation:2":     {output: "Added an empty-list hint."},
		"run_ux_flow:execution_review:2":   {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:ux_review:2":          {output: "VERDICT: PASS\nFixed."},
		"run_ux_flow:quality_validation:1": {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:completion:1":         {output: "Closed."},
	}, "succeeded")
	if review := requestPrompt(t, adapter, "run_ux_flow:execution_review:2"); !strings.Contains(review, "Attempt 1 - Execution Review - Passed\nThe work does what was asked.") {
		t.Fatalf("an earlier pass is not shown as a pass:\n%s", review)
	}
	if ux := requestPrompt(t, adapter, "run_ux_flow:ux_review:2"); !strings.Contains(ux, "Review - Rework Required\nThe empty list shows no hint of what to do first.") {
		t.Fatalf("an earlier rework is not shown as rework:\n%s", ux)
	}
}

// The builder, the reviews and the validations are told which showcases
// the run has, so they can open the mockup the user agreed in planning.
func TestTheCrewIsToldTheRunsShowcases(t *testing.T) {
	db := testdb.Open(t)
	seedUXReviewFlowRun(t, db, 2)
	mustExec(t, db, `INSERT INTO showcases(showcase_id,run_id,title,created_at) VALUES('shc_kept','run_ux_flow','Habit Tracker Mockup','2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO showcase_versions(showcase_id,version,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('shc_kept',1,'msg','call',?,3,'2026-03-01T12:00:00Z','abc')`, strings.Repeat("a", 64))
	adapter := runUXReviewFlow(t, db, map[string]scriptedExecutionStep{
		"run_ux_flow:execution_kickoff:1":  {output: "Kickoff confirmed."},
		"run_ux_flow:implementation:1":     {output: "Built the app."},
		"run_ux_flow:execution_review:1":   {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:ux_review:1":          {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:quality_validation:1": {output: "VERDICT: PASS\nDone."},
		"run_ux_flow:completion:1":         {output: "Closed."},
	}, "succeeded")
	const listed = "- Habit Tracker Mockup: version 1, from planning"
	for _, attempt := range []string{"implementation:1", "execution_review:1", "ux_review:1", "quality_validation:1"} {
		if prompt := requestPrompt(t, adapter, "run_ux_flow:"+attempt); !strings.Contains(prompt, "Showcases:\n"+listed) {
			t.Fatalf("%s is not told the run's showcases:\n%s", attempt, prompt)
		}
	}
}

// A showcase a step published is listed by who made it, and a later version
// says where version 1 came from.
func TestTheCrewIsToldWhoMadeEachShowcase(t *testing.T) {
	db := testdb.Open(t)
	seedUXReviewFlowRun(t, db, 2)
	mustExec(t, db, `INSERT INTO showcases(showcase_id,run_id,title,created_at) VALUES('shc_kept','run_ux_flow','Mockup','2026-03-01T12:00:00Z')`)
	for version, digest := range map[int]string{1: strings.Repeat("a", 64), 2: strings.Repeat("b", 64)} {
		mustExec(t, db, `INSERT INTO showcase_versions(showcase_id,version,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('shc_kept',?,'msg',?,?,3,'2026-03-01T12:00:00Z','abc')`, version, fmt.Sprintf("call-%d", version), digest)
	}
	loop := orchestrationLoop{db: db}
	text, err := loop.runShowcasesText(context.Background(), "run_ux_flow")
	if err != nil {
		t.Fatal(err)
	}
	if text != "- Mockup: version 2; version 1 from planning" {
		t.Fatalf("showcases = %q", text)
	}
}
