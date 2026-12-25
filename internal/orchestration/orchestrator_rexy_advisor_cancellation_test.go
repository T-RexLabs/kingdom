package orchestration

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"syscall"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
	"kingdom/internal/providers/rexy/rexytest"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

func TestRexyAdvisorCancellationReapsWorkerBeforeRelease(t *testing.T) {
	const runID = "run_advisor_cancel"
	const nodeID = "architecture_consultation"
	const attemptID = runID + ":" + nodeID + ":1"
	const model = "fixture-advisor-cancel"
	const role = "architecture-advisor"

	db := testdb.Open(t)
	seedReadyDispatchNodeRun(t, db, readyDispatchNodeRunSeed{
		RunID: runID, WorkOrderID: "order_advisor_cancel", WorkflowID: "wf_advisor_cancel",
		NodeRunID: "nr_advisor_cancel", NodeID: nodeID, NodeClass: workflow.NodeClassAdvisorConsultation,
		RequiredRole: role, AgentID: "agent_advisor", RoleIDs: []string{role, "coordinator"},
		ExtraAgents:      []readyDispatchAgentSeed{{AgentID: "agent_coordinator", RoleID: "coordinator"}},
		RexyAdvisorModel: model,
	})
	openCode := &timeoutCancelObserverAdapter{}
	advisor := &observedRexyAdvisor{
		Provider: rexy.NewArchitectureAdvisor(rexytest.Binary(t), model, providerrequest.NewAuthority(db, nil)),
		draft:    make(chan string, 1),
	}
	rt, err := newMemoryRuntime(t, Config{
		DB: db, Provider: fixtureProvider(db, openCode), Paths: DefaultBootstrapPaths(repoRoot(t)),
		YoloOutputRoot: t.TempDir(), RexyAdvisorModel: model, RexyAdvisor: advisor,
	})
	if err != nil {
		t.Fatal(err)
	}
	loop := rt.orchestrator
	loop.gitRunner = &fakeGitCommandRunner{runFn: func(string, ...string) (string, error) {
		return "", fmt.Errorf("not a git checkout")
	}}
	ctx, cancel := context.WithTimeout(t.Context(), testutil.HangTimeout)
	defer cancel()
	if err := loop.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var pid int
	select {
	case draft := <-advisor.draft:
		pid, err = strconv.Atoi(draft)
		if err != nil || pid <= 0 {
			t.Fatalf("invalid child PID %q", draft)
		}
	case <-ctx.Done():
		t.Fatal("Rexy child did not reach the streaming turn")
	}

	terminalizePreparationRun(t, loop, runID, "cancelled")
	runAdvisorCancellationPass(t, loop, ctx)
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("Rexy child still present after cancellation: %v", err)
	}
	awaitPreparationDrain(t, loop)
	if err := rt.drainExecutionOutboxUntilIdle(ctx); err != nil {
		t.Fatal(err)
	}
	runAdvisorCancellationPass(t, loop, ctx)
	var status, handoff string
	if err := db.QueryRow(`SELECT status, handoff_state FROM attempt_cancel_outbox WHERE attempt_id = ?`, attemptID).Scan(&status, &handoff); err != nil {
		t.Fatal(err)
	}
	if status != "published" || handoff != "released" {
		t.Fatalf("cancel handoff = %s/%s", status, handoff)
	}
	var answers int
	if err := db.QueryRow(`SELECT COUNT(*) FROM provider_completion_settlements WHERE attempt_id = ? AND outcome = 'success'`, attemptID).Scan(&answers); err != nil {
		t.Fatal(err)
	}
	if answers != 0 || len(openCode.cancelRequestsSnapshot()) != 0 {
		t.Fatal("cancelled Rexy attempt produced a success or sent cancellation to OpenCode")
	}
}

func runAdvisorCancellationPass(t *testing.T, loop *orchestrationLoop, ctx context.Context) {
	t.Helper()
	if admitted, err := loop.scheduleAttemptCancellations(ctx); err != nil || admitted != 1 {
		t.Fatalf("schedule cancellation: admitted=%d err=%v", admitted, err)
	}
	if err := loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
}

type observedRexyAdvisor struct {
	provider.Provider
	draft chan string
}

func (a *observedRexyAdvisor) Execute(ctx context.Context, req provider.ExecuteRequest) (provider.ExecuteResponse, error) {
	progress := req.OnProgress
	req.OnProgress = func(text string) {
		if progress != nil {
			progress(text)
		}
		select {
		case a.draft <- text:
		default:
		}
	}
	return a.Provider.Execute(ctx, req)
}
