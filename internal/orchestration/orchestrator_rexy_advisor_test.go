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
	run := runSnapshot{RexyAdvisorModel: "fixture-advisor"}
	for _, scenario := range []struct {
		name string
		node nodeDefinition
	}{
		{
			name: "another consultation role",
			node: nodeDefinition{NodeID: "risk_consultation", NodeClass: workflow.NodeClassAdvisorConsultation, RequiredRole: "risk-advisor"},
		},
		{
			name: "architecture advisor outside consultation",
			node: nodeDefinition{NodeID: "architecture_consultation", NodeClass: workflow.NodeClassAdvisorySynthesis, RequiredRole: "architecture-advisor"},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if usesRexyAdvisor(run, scenario.node) {
				t.Fatal("node outside the advisor pilot was routed to Rexy")
			}
		})
	}
}

func TestRexyAdvisorDispatch(t *testing.T) {
	const model = "fixture-advisor"
	for _, scenario := range []struct {
		name, pin, configuredModel          string
		wantStatus                          string
		wantRexyBindings, wantOpenCodeCalls int
		wantResponse                        string
	}{
		{name: "pinned consultation", pin: model, configuredModel: model, wantStatus: "succeeded", wantRexyBindings: 1, wantResponse: "Canonical architecture advice."},
		{name: "invalid response", pin: "fixture-advisor-invalid", configuredModel: "fixture-advisor-invalid", wantStatus: "failed", wantRexyBindings: 1},
		{name: "existing run stays on OpenCode", configuredModel: model, wantStatus: "succeeded", wantOpenCodeCalls: 1},
		{name: "removed configuration", pin: model, wantStatus: "failed"},
		{name: "changed model", pin: model, configuredModel: "other-advisor", wantStatus: "failed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const role = "architecture-advisor"
			db := testdb.Open(t)
			seedReadyDispatchNodeRun(t, db, readyDispatchNodeRunSeed{
				RunID: "run_advisor", WorkOrderID: "order_advisor", WorkflowID: "wf_advisor",
				NodeRunID: "nr_advisor", NodeID: "architecture_consultation", NodeClass: workflow.NodeClassAdvisorConsultation,
				RequiredRole: role, AgentID: "agent_advisor", RoleIDs: []string{role, "coordinator"},
				ExtraAgents:      []readyDispatchAgentSeed{{AgentID: "agent_coordinator", RoleID: "coordinator"}},
				RexyAdvisorModel: scenario.pin,
			})
			adapter := &sequenceExecutionAdapter{outputs: []string{"OpenCode architecture advice."}}
			cfg := Config{DB: db, Provider: fixtureProvider(db, adapter), Paths: DefaultBootstrapPaths(repoRoot(t)), YoloOutputRoot: t.TempDir()}
			if scenario.configuredModel != "" {
				cfg.RexyAdvisorModel = scenario.configuredModel
				cfg.RexyAdvisor = rexy.NewArchitectureAdvisor(rexytest.Binary(t), scenario.configuredModel, providerrequest.NewAuthority(db, nil))
			}
			rt, err := newMemoryRuntime(t, cfg)
			if err != nil {
				t.Fatal(err)
			}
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
			if status != scenario.wantStatus || bindings != scenario.wantRexyBindings || calls != scenario.wantOpenCodeCalls {
				_ = rt.ForceClose()
				t.Fatalf("status=%s Rexy bindings=%d OpenCode calls=%d; want %s, %d, %d", status, bindings, calls, scenario.wantStatus, scenario.wantRexyBindings, scenario.wantOpenCodeCalls)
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
