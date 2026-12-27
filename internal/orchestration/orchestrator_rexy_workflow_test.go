package orchestration

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/rexy"
	"kingdom/internal/providers/rexy/rexytest"
	"kingdom/internal/testutil/testdb"
)

func TestNativeRexyWorkflowDispatchWithoutOpenCode(t *testing.T) {
	for _, node := range []struct {
		id, class, role string
	}{
		{"architecture_consultation", workflow.NodeClassAdvisorConsultation, "architecture-advisor"},
		{"risk_consultation", workflow.NodeClassAdvisorConsultation, "risk-advisor"},
		{"systems_consultation", workflow.NodeClassAdvisorConsultation, "systems-advisor"},
		{"usability_consultation", workflow.NodeClassAdvisorConsultation, "usability-advisor"},
		{"advisory_synthesis", workflow.NodeClassAdvisorySynthesis, "coordinator"},
		{"plan_drafting", workflow.NodeClassPlanDrafting, "plan-author"},
		{"delegated_execution", workflow.NodeClassDelegatedExecution, "builder"},
		{"execution_review", workflow.NodeClassExecutionReview, "reviewer"},
		{"qa_validation", workflow.NodeClassValidationGates, "qa-validator"},
		{"security_validation", workflow.NodeClassValidationGates, "security-validator"},
		{"resilience_validation", workflow.NodeClassValidationGates, "resilience-validator"},
		{"open_items", workflow.NodeClassOpenItems, "coordinator"},
	} {
		t.Run(node.id, func(t *testing.T) {
			assertNativeRexyWorkflowDispatch(t, node.id, node.class, node.role)
		})
	}
}

func assertNativeRexyWorkflowDispatch(t *testing.T, nodeID, nodeClass, role string) {
	t.Helper()
	model := "fixture-workflow"
	if role == "builder" {
		model = "fixture-workflow-builder"
	}
	wantReply := "Canonical native workflow reply."
	switch nodeClass {
	case workflow.NodeClassExecutionReview, workflow.NodeClassValidationGates:
		model = "fixture-workflow-gate"
		wantReply = "VERDICT: PASS\nFixture check passed."
	case workflow.NodeClassOpenItems:
		model = "fixture-workflow-open-items"
		wantReply = "## Open Items\n- Confirm the fixture requirements."
	}
	db := seedNativeRexyWorkflow(t, nodeID, nodeClass, role, model)
	if nodeClass == workflow.NodeClassOpenItems {
		seedRexyOpenItemsPredecessor(t, db)
	}
	if role == "builder" {
		seedRexySnapshotReviewer(t, db)
	}
	rt := newNativeRexyFixtureRuntime(t, db, model)
	loop := rt.orchestrator
	if nodeClass == workflow.NodeClassOpenItems {
		advanceRexyFixtureWorkflow(t, rt)
	}
	advanceRexyFixtureWorkflow(t, rt)

	var status string
	if err := db.QueryRow(`SELECT node_status FROM node_runs WHERE node_run_id = 'nr_native_rexy'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "succeeded" {
		var code, detail string
		_ = db.QueryRow(`SELECT failure_code, failure_text FROM attempt_executions WHERE node_run_id = 'nr_native_rexy'`).Scan(&code, &detail)
		t.Fatalf("node status = %q, want succeeded (failure %q: %s)", status, code, detail)
	}

	invocationID := assertNativeRexySettlement(t, db, "nr_native_rexy")
	assertRexyAdvisorResponse(t, loop, invocationID, wantReply)
	if role == "builder" {
		assertRexyFixtureGrant(t, db, invocationID, "edit")
		advanceRexyFixtureWorkflow(t, rt)
		assertRexySnapshotReview(t, rt, db)
	} else {
		assertRexyFixtureGrant(t, db, invocationID, "read")
	}
}

func seedNativeRexyWorkflow(t *testing.T, nodeID, nodeClass, role, model string) *sql.DB {
	t.Helper()
	db := testdb.Open(t)
	// Set immutable ownership at insertion, without changing the shared seed's default.
	mustExec(t, db, fmt.Sprintf(`CREATE TEMP TRIGGER seed_native_rexy_owner BEFORE INSERT ON workflow_runs
		WHEN NEW.backend_engine = 'opencode' BEGIN
			INSERT INTO workflow_runs (run_id, work_order_id, workflow_definition_id, run_status, plan_state,
				row_version, created_at, updated_at, backend_engine, model_selection_json)
			VALUES (NEW.run_id, NEW.work_order_id, NEW.workflow_definition_id, NEW.run_status, NEW.plan_state,
				NEW.row_version, NEW.created_at, NEW.updated_at, 'rexy', '{"global":{"model":%q}}');
			SELECT RAISE(IGNORE);
		END`, "openai/"+model))
	roles := []string{role}
	var extraAgents []readyDispatchAgentSeed
	if role != "coordinator" {
		roles = append(roles, "coordinator")
		extraAgents = append(extraAgents, readyDispatchAgentSeed{AgentID: "agent_coordinator", RoleID: "coordinator"})
	}
	seedReadyDispatchNodeRun(t, db, readyDispatchNodeRunSeed{
		RunID: "run_native_rexy", WorkOrderID: "order_native_rexy", WorkflowID: "wf_native_rexy",
		NodeRunID: "nr_native_rexy", NodeID: nodeID, NodeClass: nodeClass,
		RequiredRole: role, AgentID: "agent_native_rexy", RoleIDs: roles, ExtraAgents: extraAgents,
	})
	mustExec(t, db, `UPDATE workflow_runs SET max_execution_review_cycles = 1, max_validation_rework_cycles = 1 WHERE run_id = 'run_native_rexy'`)
	return db
}

func newNativeRexyFixtureRuntime(t *testing.T, db *sql.DB, model string) *Runtime {
	t.Helper()
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "fixture.txt"), []byte("Fixture workspace contents.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(Config{
		DB: db, ProviderEngine: "rexy", Paths: DefaultBootstrapPaths(repoRoot(t)),
		RexyWorkflow:  rexy.NewWorkflowExecutor(rexytest.Binary(t), model, providerrequest.NewAuthority(db, nil), nil),
		WorkspaceRoot: t.TempDir(), YoloOutputRoot: project,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.ForceClose(); err != nil {
			t.Errorf("close runtime: %v", err)
		}
	})
	rt.orchestrator.gitRunner = &fakeGitCommandRunner{runFn: func(string, ...string) (string, error) {
		return "", errors.New("not a git checkout")
	}}
	return rt
}

func assertNativeRexySettlement(t *testing.T, db *sql.DB, nodeRunID string) string {
	t.Helper()
	var invocationID, instanceID string
	var dispatched, closed bool
	err := db.QueryRow(`SELECT s.provider_invocation_id, r.instance_id, r.dispatch_issued_at IS NOT NULL, r.admission_closed_at IS NOT NULL
		FROM provider_completion_settlements s
		JOIN provider_requests r ON r.run_invocation_id = s.provider_invocation_id
		JOIN attempt_executions a ON a.canonical_settlement_id = s.settlement_id
		WHERE s.node_run_id = ?`, nodeRunID).Scan(&invocationID, &instanceID, &dispatched, &closed)
	if err != nil {
		t.Fatalf("load canonical settlement and request: %v", err)
	}
	if instanceID != rexy.WorkflowInstanceID || !dispatched || !closed {
		t.Fatalf("canonical instance = %q, dispatched = %t, admission closed = %t", instanceID, dispatched, closed)
	}
	return invocationID
}

func assertRexyFixtureGrant(t *testing.T, db *sql.DB, invocationID, tool string) {
	t.Helper()
	var grants, completed int
	err := db.QueryRow(`SELECT COUNT(*), COUNT(CASE WHEN g.tool = ? AND g.message_id = 'turn-1' AND g.call_id = 'turn-1-call-1'
		AND g.outcome = 'completed' AND g.native_started = 1 AND json_extract(g.input_json, '$.path') = 'fixture.txt' THEN 1 END)
		FROM provider_tool_grants g JOIN provider_requests r ON r.binding_id = g.binding_id
		WHERE r.run_invocation_id = ?`, tool, invocationID).Scan(&grants, &completed)
	if err != nil {
		t.Fatal(err)
	}
	if grants != 1 || completed != 1 {
		t.Fatalf("native grants = %d, matching completed %s calls = %d; want one of each", grants, tool, completed)
	}
}

func advanceRexyFixtureWorkflow(t *testing.T, rt *Runtime) {
	t.Helper()
	if err := rt.orchestrator.Tick(t.Context()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	awaitPreparationDrain(t, rt.orchestrator)
	if err := rt.drainExecutionOutboxUntilIdle(t.Context()); err != nil {
		t.Fatalf("drain executions: %v", err)
	}
}

func seedRexyOpenItemsPredecessor(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at)
		VALUES ('plan-author', 'Plan Author', 1, '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at)
		VALUES ('wn_fixture_plan', 'wf_native_rexy', 'plan_drafting', 'plan-author', 'plan_drafting', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_edges (workflow_edge_id, workflow_definition_id, from_node_id, to_node_id, on_condition, created_at)
		VALUES ('we_fixture_open_items', 'wf_native_rexy', 'plan_drafting', 'open_items', 'always', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `UPDATE node_runs SET node_status = 'pending' WHERE node_run_id = 'nr_native_rexy'`)
}

func seedRexySnapshotReviewer(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at)
		VALUES ('reviewer', 'Reviewer', 1, '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at)
		VALUES ('wn_fixture_review', 'wf_native_rexy', 'execution_review', 'reviewer', 'execution_review', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_edges (workflow_edge_id, workflow_definition_id, from_node_id, to_node_id, on_condition, created_at)
		VALUES ('we_fixture_snapshot_review', 'wf_native_rexy', 'delegated_execution', 'execution_review', 'always', '2026-03-01T12:00:00Z')`)
}

func assertRexySnapshotReview(t *testing.T, rt *Runtime, db *sql.DB) {
	t.Helper()
	var status, input, result, invocation string
	err := db.QueryRow(`SELECT n.node_status, COALESCE(a.base_snapshot_id, ''), COALESCE(b.result_snapshot_id, ''), COALESCE(s.provider_invocation_id, '')
		FROM node_runs n
		JOIN attempt_executions b ON b.node_run_id = 'nr_native_rexy'
		LEFT JOIN attempt_executions a ON a.node_run_id = n.node_run_id
		LEFT JOIN provider_completion_settlements s ON s.settlement_id = a.canonical_settlement_id
		WHERE n.run_id = 'run_native_rexy' AND n.node_id = 'execution_review'`).Scan(&status, &input, &result, &invocation)
	if err != nil {
		t.Fatalf("load review and its builder snapshot: %v", err)
	}
	if status != "succeeded" || input == "" || input != result || invocation == "" {
		t.Fatalf("review status = %q, input = %q, builder result = %q, invocation = %q", status, input, result, invocation)
	}
	assertRexyFixtureGrant(t, db, invocation, "read")
	assertRexyAdvisorResponse(t, rt.orchestrator, invocation, "VERDICT: PASS\nFixture check passed.")
}
