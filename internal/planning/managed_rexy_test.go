package planning

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
	"kingdom/internal/state"
)

// The offline server interprets fixture commands only at the start of the
// submitted prompt. Inject one after the planner has staged its transcript.
type managedOfflinePlanner struct {
	plannerExecutor
	prompt string
}

func (p managedOfflinePlanner) Execute(ctx context.Context, req provider.ExecuteRequest) (provider.ExecuteResponse, error) {
	req.OpenPrompt = func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(p.prompt)), nil
	}
	return p.plannerExecutor.Execute(ctx, req)
}

func TestManagedRexyPlanningToolBoundary(t *testing.T) {
	binary := os.Getenv("KINGDOM_REXY_SERVER")
	if binary == "" {
		t.Skip("set KINGDOM_REXY_SERVER to the managed rexy-server candidate")
	}
	for _, scenario := range []struct {
		name   string
		prompt string
		reads  int
	}{
		{"read", `:tools [{"name":"read","arguments":{"path":"notes.txt"}}]`, 1},
		{"edit", `:tools [{"name":"edit","arguments":{"operation":"create","path":"forbidden.txt","old_text":"","new_text":"unexpected"}}]`, 0},
		{"shell", `:tools [{"name":"shell","arguments":{"command":"touch forbidden.txt"}}]`, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			checkManagedPlanningTool(t, binary, scenario.prompt, scenario.reads)
		})
	}
}

func checkManagedPlanningTool(t *testing.T, binary, prompt string, reads int) {
	t.Helper()
	ctx := t.Context()
	client, err := rexy.StartManaged(ctx, binary, filepath.Join(t.TempDir(), "state"), "offline", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	db := stateTestDB(t)
	store := state.NewPlanningStore(db)
	root := t.TempDir()
	marker := rand.Text()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	agent := NewManagedRexyAgent(client, "offline", providerrequest.NewAuthority(db, nil)).(*OpenCodeAgent)
	agent.executor = managedOfflinePlanner{plannerExecutor: agent.executor, prompt: prompt}
	service := NewService(store, agent, root, func() string { return time.Now().UTC().Format(time.RFC3339Nano) }, deterministicID())
	defer service.Close(context.Background())
	session, err := service.CreateSession(ctx, "Managed planning", `{"model":"offline"}`)
	if err != nil {
		t.Fatal(err)
	}
	input := CreateOperationInput{Type: state.PlanningOperationTypeReply, ReplySource: state.PlanningTextFromString("Exercise the planning tool boundary.")}
	created, err := service.CreateOperation(ctx, session.PlanningSessionID, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.runner.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	op, found, err := store.GetOperation(ctx, created.Operation.OperationID)
	if err != nil || !found {
		t.Fatalf("read planning operation: found=%v, error=%v", found, err)
	}
	if reads == 0 {
		if op.Status != state.PlanningOperationStatusFailed {
			t.Fatalf("forbidden tool must fail the operation, got %s", op.Status)
		}
	} else {
		if op.Status != state.PlanningOperationStatusSucceeded || op.ResultRef == nil {
			t.Fatalf("read operation did not succeed: %+v", op)
		}
		msg, err := store.GetMessageInSession(ctx, session.PlanningSessionID, *op.ResultRef)
		if err != nil || !strings.Contains(msg.ContentMarkdown, marker) {
			t.Fatalf("read result did not reach the model reply: %v", err)
		}
	}
	var grants, completedReads int
	err = db.QueryRow(`SELECT count(*), count(CASE WHEN tool='read' AND outcome='completed' THEN 1 END) FROM provider_tool_grants`).Scan(&grants, &completedReads)
	if err != nil || grants != reads || completedReads != reads {
		t.Fatalf("planning grants: total=%d completed reads=%d, error=%v", grants, completedReads, err)
	}
	if _, err := os.Stat(filepath.Join(root, "forbidden.txt")); !os.IsNotExist(err) {
		t.Fatalf("planning must not create files: %v", err)
	}
}

func TestManagedRexyPlansFromRepository(t *testing.T) {
	backend := os.Getenv("KINGDOM_REXY_LIVE")
	if backend == "" {
		t.Skip("requires explicit live provider and model")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	client, err := rexy.StartManaged(ctx, os.Getenv("KINGDOM_REXY_SERVER"), filepath.Join(t.TempDir(), "state"), backend, "default", os.Getenv("KINGDOM_REXY_TEST_EFFORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	model := os.Getenv("KINGDOM_REXY_TEST_MODEL")
	db := stateTestDB(t)
	store := state.NewPlanningStore(db)
	agent := NewManagedRexyAgent(client, model, providerrequest.NewAuthority(db, nil))
	root := t.TempDir()
	marker := rand.Text()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("Release code: "+marker), 0600); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, agent, root, func() string { return time.Now().UTC().Format(time.RFC3339Nano) }, deterministicID())
	defer service.Close(context.Background())
	selection, _ := json.Marshal(map[string]string{"model": model})
	session, err := service.CreateSession(ctx, "Managed planning", string(selection))
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.CreateOperation(ctx, session.PlanningSessionID, CreateOperationInput{Type: state.PlanningOperationTypeReply, ReplySource: state.PlanningTextFromString("We are planning a release. Read notes.txt in this project with the read tool. Tell me the exact release code in one sentence before we proceed.")})
	if err != nil {
		t.Fatal(err)
	}
	if err = service.runner.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	op, found, err := store.GetOperation(ctx, created.Operation.OperationID)
	if err != nil || !found || op.Status != state.PlanningOperationStatusSucceeded || op.ResultRef == nil {
		t.Fatalf("planning failed: %+v %v", op, err)
	}
	msg, err := store.GetMessageInSession(ctx, session.PlanningSessionID, *op.ResultRef)
	if err != nil || !strings.Contains(msg.ContentMarkdown, marker) {
		t.Fatalf("missing repository evidence: wanted %q got %q, %v", marker, msg.ContentMarkdown, err)
	}
	var receipts int
	if err = db.QueryRow("SELECT count(*) FROM provider_tool_grants WHERE tool='read' AND outcome='completed'").Scan(&receipts); err != nil || receipts == 0 {
		t.Fatalf("missing receipts: %v", err)
	}
	t.Log(backend, model, "planning answer and read receipts verified", receipts)
}
