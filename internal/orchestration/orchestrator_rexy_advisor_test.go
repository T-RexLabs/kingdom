package orchestration

import (
	"fmt"
	"io"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/rexy"
	"kingdom/internal/providers/rexy/rexytest"
	"kingdom/internal/testutil/testdb"
)

func TestRexyFixtureProcess(t *testing.T) {
	rexytest.RunFixtureProcess(t)
}

func TestRexyAdvisorScope(t *testing.T) {
	for _, scenario := range []struct {
		name string
		node nodeDefinition
		all  bool
	}{
		{
			name: "another consultation role",
			node: nodeDefinition{NodeID: "risk_consultation", NodeClass: workflow.NodeClassAdvisorConsultation, RequiredRole: "risk-advisor"},
		},
		{
			name: "architecture advisor outside consultation",
			node: nodeDefinition{NodeID: "architecture_consultation", NodeClass: workflow.NodeClassAdvisorySynthesis, RequiredRole: "architecture-advisor"},
			all:  true,
		},
		{
			name: "unlisted role with expanded scope",
			node: nodeDefinition{NodeClass: workflow.NodeClassAdvisorConsultation, RequiredRole: "custom-advisor"},
			all:  true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			run := runSnapshot{RexyAdvisorModel: "fixture-advisor", RexyAllBundledConsultations: scenario.all}
			if usesRexyAdvisor(run, scenario.node) {
				t.Fatal("node outside the advisor pilot was routed to Rexy")
			}
		})
	}
}

func TestRexyAdvisorDispatch(t *testing.T) {
	const model = "fixture-advisor"
	const reply = "Canonical architecture advice."
	for _, scenario := range []struct {
		name, pin, configuredModel          string
		wantStatus                          string
		wantRexyBindings, wantExecutorCalls int
		wantResponse                        string
		role, nodeID                        string
		rexyOwned                           bool
		rexyOnlyRuntime                     bool
		all                                 bool
	}{
		{name: "pinned consultation", pin: model, configuredModel: model, wantStatus: "succeeded", wantRexyBindings: 1, wantResponse: reply},
		{name: "invalid response", pin: "fixture-advisor-invalid", configuredModel: "fixture-advisor-invalid", wantStatus: "failed", wantRexyBindings: 1},
		{name: "existing run stays on OpenCode", configuredModel: model, wantStatus: "succeeded", wantExecutorCalls: 1},
		{name: "removed configuration", pin: model, wantStatus: "failed"},
		{name: "changed model", pin: model, configuredModel: "other-advisor", wantStatus: "failed"},
		{name: "Rexy-owned run cannot use either pilot backend", rexyOwned: true, pin: model, configuredModel: model, wantStatus: "failed"},
		{name: "OpenCode-owned run cannot use Rexy workflow executor", rexyOnlyRuntime: true, wantStatus: "failed"},
		{name: "Rexy-owned run uses its workflow executor", rexyOwned: true, rexyOnlyRuntime: true, wantStatus: "succeeded", wantExecutorCalls: 1},
		{
			name: "risk advisor", role: "risk-advisor", nodeID: "risk_consultation", all: true,
			pin: model, configuredModel: model, wantStatus: "succeeded", wantRexyBindings: 1, wantResponse: reply,
		},
		{
			name: "systems advisor", role: "systems-advisor", nodeID: "systems_consultation", all: true,
			pin: model, configuredModel: model, wantStatus: "succeeded", wantRexyBindings: 1, wantResponse: reply,
		},
		{
			name: "usability advisor", role: "usability-advisor", nodeID: "usability_consultation", all: true,
			pin: model, configuredModel: model, wantStatus: "succeeded", wantRexyBindings: 1, wantResponse: reply,
		},
		{
			name: "architecture-only run uses OpenCode for risk", role: "risk-advisor", nodeID: "risk_consultation",
			pin: model, configuredModel: model, wantStatus: "succeeded", wantExecutorCalls: 1,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			role, nodeID := scenario.role, scenario.nodeID
			if role == "" {
				role, nodeID = "architecture-advisor", "architecture_consultation"
			}
			db := testdb.Open(t)
			if scenario.rexyOwned {
				mustExec(t, db, `CREATE TEMP TRIGGER seed_rexy_owner BEFORE INSERT ON workflow_runs
					WHEN NEW.backend_engine = 'opencode' BEGIN
					INSERT INTO workflow_runs (run_id, work_order_id, workflow_definition_id, run_status, plan_state,
						row_version, created_at, updated_at, backend_engine, rexy_advisor_model, rexy_all_bundled_consultations)
					VALUES (NEW.run_id, NEW.work_order_id, NEW.workflow_definition_id, NEW.run_status, NEW.plan_state,
						NEW.row_version, NEW.created_at, NEW.updated_at, 'rexy', NEW.rexy_advisor_model, NEW.rexy_all_bundled_consultations);
					SELECT RAISE(IGNORE);
				END`)
			}
			seedReadyDispatchNodeRun(t, db, readyDispatchNodeRunSeed{
				RunID: "run_advisor", WorkOrderID: "order_advisor", WorkflowID: "wf_advisor",
				NodeRunID: "nr_advisor", NodeID: nodeID, NodeClass: workflow.NodeClassAdvisorConsultation,
				RequiredRole: role, AgentID: "agent_advisor", RoleIDs: []string{role, "coordinator"},
				ExtraAgents:                 []readyDispatchAgentSeed{{AgentID: "agent_coordinator", RoleID: "coordinator"}},
				RexyAdvisorModel:            scenario.pin,
				RexyAllBundledConsultations: scenario.all,
			})
			adapter := &sequenceExecutionAdapter{outputs: []string{"Fixture architecture advice."}}
			cfg := Config{DB: db, Provider: fixtureProvider(db, adapter), Paths: DefaultBootstrapPaths(repoRoot(t)), WorkspaceRoot: t.TempDir(), YoloOutputRoot: t.TempDir()}
			if scenario.rexyOnlyRuntime {
				cfg.ProviderEngine = "rexy"
				cfg.RexyWorkflow = cfg.Provider
				cfg.Provider = nil
			}
			if scenario.configuredModel != "" {
				cfg.RexyAdvisorModel = scenario.configuredModel
				cfg.RexyAdvisor = rexy.NewArchitectureAdvisor(rexytest.Binary(t), scenario.configuredModel, providerrequest.NewAuthority(db, nil))
			}
			rt, err := NewRuntime(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rt.ForceClose(); err != nil {
					t.Errorf("close runtime: %v", err)
				}
			})
			loop := rt.orchestrator
			loop.gitRunner = &fakeGitCommandRunner{runFn: func(string, ...string) (string, error) {
				return "", fmt.Errorf("not a git checkout")
			}}
			if err := loop.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			awaitPreparationDrain(t, loop)
			if err := rt.drainExecutionOutboxUntilIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			var status string
			if err := db.QueryRow(`SELECT node_status FROM node_runs WHERE node_run_id = 'nr_advisor'`).Scan(&status); err != nil {
				t.Fatal(err)
			}
			var bindings int
			if err := db.QueryRow(`SELECT COUNT(*) FROM provider_requests WHERE instance_id = ?`, rexy.AdvisorInstanceID).Scan(&bindings); err != nil {
				t.Fatal(err)
			}
			calls := adapter.callsCount()
			if status != scenario.wantStatus || bindings != scenario.wantRexyBindings || calls != scenario.wantExecutorCalls {
				t.Fatalf("status=%s advisor bindings=%d fixture executor calls=%d; want %s, %d, %d", status, bindings, calls, scenario.wantStatus, scenario.wantRexyBindings, scenario.wantExecutorCalls)
			}
			if bindings > 0 {
				var invocationID string
				var dispatched, closed bool
				err := db.QueryRow(`SELECT s.provider_invocation_id, r.dispatch_issued_at IS NOT NULL, r.admission_closed_at IS NOT NULL
					FROM provider_completion_settlements s
					JOIN provider_requests r ON r.run_invocation_id = s.provider_invocation_id
					JOIN attempt_executions a ON a.canonical_settlement_id = s.settlement_id
					WHERE s.node_run_id = 'nr_advisor' AND r.instance_id = ?`, rexy.AdvisorInstanceID).Scan(&invocationID, &dispatched, &closed)
				if err != nil {
					t.Fatal(err)
				}
				if !dispatched || !closed {
					t.Fatalf("dispatched=%t, admission closed=%t", dispatched, closed)
				}
				assertRexyAdvisorResponse(t, loop, invocationID, scenario.wantResponse)
			}
		})
	}
}

func assertRexyAdvisorResponse(t *testing.T, loop *orchestrationLoop, invocationID, want string) {
	t.Helper()
	settlement, found, err := loop.executionStore.GetProviderCompletionSettlementByInvocation(t.Context(), invocationID)
	if err != nil || !found {
		t.Fatalf("get canonical settlement: found=%t, err=%v", found, err)
	}
	if want == "" {
		if settlement.FinalText != "" || settlement.FinalTextRef != nil {
			t.Fatal("invalid reply produced canonical answer text")
		}
		return
	}
	if settlement.FinalTextRef == nil {
		t.Fatal("no canonical answer reference")
	}
	reader, err := loop.executionStore.OpenProviderContent(t.Context(), *settlement.FinalTextRef)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	text, err := io.ReadAll(reader)
	if err != nil || string(text) != want {
		t.Fatalf("canonical answer=%q, want %q; err=%v", text, want, err)
	}
}
