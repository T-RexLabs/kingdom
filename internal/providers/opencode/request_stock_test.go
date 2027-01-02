package opencode

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/state"
)

// stockHarness runs managed requests against the real OpenCode server with a
// deterministic model and a migrated canonical database.
type stockHarness struct {
	*ownerFixture
	service *Service
	model   *fakeModel
	config  ServiceConfig
	// requests numbers the requests of scriptedTools.
	requests int
}

func newStockHarness(t *testing.T) *stockHarness {
	t.Helper()
	return newStockHarnessWith(t, nil)
}

// stockHome is the isolated account a stock server runs as.
type stockHome struct {
	home string
	// config is the user's global OpenCode configuration folder.
	config string
}

// stockBinary is the OpenCode release the stock tests run against. `make test`
// downloads the pinned one; a plain `go test` skips these tests.
func stockBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("KINGDOM_OPENCODE_V2_TEST_BINARY")
	if binary == "" {
		t.Skip("set KINGDOM_OPENCODE_V2_TEST_BINARY to an OpenCode binary, as make test does, to run the stock tests")
	}
	return binary
}

// newStockHarnessWith lets a test shape the account's home and environment
// before the server starts.
func newStockHarnessWith(t *testing.T, prepare func(h *stockHarness, account stockHome)) *stockHarness {
	t.Helper()
	binary := stockBinary(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &stockHarness{ownerFixture: newOwnerFixture(t, root), model: newFakeModel(t)}
	fixtureModel := map[string]any{"name": "scripted", "capabilities": map[string]any{"tools": true, "input": []string{"text"}, "output": []string{"text"}}, "limit": map[string]any{"context": 200000, "output": 4096}}
	// A model that accepts images, for screenshots.
	seeingModel := map[string]any{"name": "seeing", "capabilities": map[string]any{"tools": true, "input": []string{"text", "image"}, "output": []string{"text"}}, "limit": map[string]any{"context": 200000, "output": 4096}}
	config, err := json.Marshal(map[string]any{"providers": map[string]any{"fixture": map[string]any{
		"name": "Local Fixture", "package": "@opencode/ai/providers/openai-compatible",
		"settings": map[string]any{"baseURL": h.model.URL(), "apiKey": "disposable", "encoding": "none"},
		// OpenCode offers patch instead of edit and write to models with a GPT name.
		"models": map[string]any{"scripted": fixtureModel, "gpt-scripted": fixtureModel, "seeing": seeingModel},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"), "LANG=en_US.UTF-8", "HOME=" + filepath.Join(root, "home"), "TMPDIR=" + filepath.Join(root, "tmp"),
		"OPENCODE_DB=" + filepath.Join(root, "opencode.db"), "OPENCODE_CONFIG_CONTENT=" + string(config),
		"OPENCODE_DISABLE_MODELS_FETCH=1", "OPENCODE_DISABLE_FFF=1",
		// No stock test reaches the internet: an https request, such as a web
		// search, fails at a proxy that isn't there. The fixture model is http.
		"HTTPS_PROXY=http://127.0.0.1:9",
		"XDG_CONFIG_HOME=" + filepath.Join(root, "xdg-config"), "XDG_DATA_HOME=" + filepath.Join(root, "xdg-data"),
		"XDG_CACHE_HOME=" + filepath.Join(root, "xdg-cache"), "XDG_STATE_HOME=" + filepath.Join(root, "xdg-state"),
	}
	for _, name := range []string{"home", "tmp", "xdg-config", "xdg-data", "xdg-cache", "xdg-state"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.config = ServiceConfig{
		BinaryPath: binary, WorkDir: h.workspace, RuntimeRoot: filepath.Join(root, "runtime"), RunHomesRoot: filepath.Join(root, "homes"), Env: env,
		Requests: providerrequest.NewAuthority(h.db, func() time.Time { return time.Now().UTC() }),
		Sessions: state.NewProviderSessionLedger(h.db),
	}
	if prepare != nil {
		prepare(h, stockHome{home: filepath.Join(root, "home"), config: filepath.Join(root, "xdg-config", "opencode")})
	}
	h.startService(t)
	return h
}

func (h *stockHarness) startService(t *testing.T) {
	t.Helper()
	service, err := NewService(h.config)
	if err != nil {
		t.Fatal(err)
	}
	// Protocol-only fixtures can exercise shell-capable profiles on hosts
	// without containment. Tests that execute a shell use the real probe.
	service.probeShell = func(context.Context, bool) error { return nil }
	h.service = service
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Errorf("close service: %v", err)
		}
	})
}

func (h *stockHarness) planningRequest(invocation, operation, prompt string) ExecuteRequest {
	req := ExecuteRequest{
		InvocationID: invocation, AttemptID: operation, WorkspacePath: h.workspace, Model: "fixture/scripted", Agent: "planning-assistant",
		System: "PINNED SYSTEM " + invocation, OpenPrompt: openText(prompt), FirstEventTimeout: 30 * time.Second, StreamInactivityTimeout: 30 * time.Second,
	}
	return req
}

func (h *stockHarness) run(session, operation, invocation string, req ExecuteRequest) (Prepared, ExecuteResponse, error) {
	h.t.Helper()
	h.planningOwner(session, operation, invocation)
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	h.bindPlanning(prepared, operation, invocation)
	response, err := h.service.Execute(context.Background(), req)
	return prepared, response, err
}

func TestStockPlanningRequestIsVerifiedAndLeftForSettlement(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	var progress strings.Builder
	req := h.planningRequest("inv-1", "op-1", "TEXT:hello")
	req.OnProgress = func(text string) { progress.WriteString(text) }
	prepared, response, err := h.run("session-1", "op-1", "inv-1", req)
	if err != nil {
		t.Fatal(err)
	}
	observation := response.StreamObservation
	if err := providerexecution.ValidateServerResponseSuccess(observation); err != nil {
		t.Fatalf("verified response failed structural validation: %v", err)
	}
	if response.Outcome.State != "success" {
		t.Fatalf("outcome %#v", response.Outcome)
	}
	if observation.Request == nil || observation.Request.Identity != prepared.Identity || observation.Request.Terminal.Outcome != providerexecution.RequestOutcomeSucceeded {
		t.Fatalf("unexpected request observation: %#v", observation.Request)
	}
	if response.OutputPreview != "hello" || progress.String() != "hello" {
		t.Fatalf("preview=%q progress=%q", response.OutputPreview, progress.String())
	}
	binding, found, err := providerrequest.ForOwner(context.Background(), h.db, providerrequest.Owner{Kind: providerrequest.OwnerPlanning, InvocationID: "inv-1"})
	if err != nil || !found {
		t.Fatalf("binding %v %v", found, err)
	}
	// The terminal becomes the request's evidence when it settles.
	if binding.DispatchIssuedAt == "" || binding.AdmissionClosedAt == "" || binding.TerminalReference != nil {
		t.Fatalf("binding facts %#v", binding)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, binding.ID); err != nil {
		t.Fatal(err)
	}
	calls := h.model.Calls()
	if len(calls) != 1 || len(calls[0].System) == 0 || !strings.Contains(strings.Join(calls[0].System, "\n"), "PINNED SYSTEM inv-1") {
		t.Fatalf("model did not receive the pinned system instruction: %#v", calls)
	}
	if observation.ReleaseContent == nil {
		t.Fatal("staged content cannot be released")
	}
	if err := observation.ReleaseContent(); err != nil {
		t.Fatal(err)
	}
}

func (h *stockHarness) builderRequest(invocation, attempt, prompt string) ExecuteRequest {
	req := h.planningRequest(invocation, attempt, prompt)
	req.Agent, req.RunID = "builder", "run"
	return req
}

func TestStockWriteIsAdmittedReceiptedAndMatched(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.runOwner("attempt-1", "inv-run")
	req := h.builderRequest("inv-run", "attempt-1", "WRITE:created.txt")
	var activity []ExecuteActivityObservation
	req.OnActivity = func(observation ExecuteActivityObservation) { activity = append(activity, observation) }
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-1", "inv-run")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(h.workspace, "created.txt")); err != nil || string(raw) != "hello\n" {
		t.Fatalf("the write did not happen exactly once: %q %v", raw, err)
	}
	if err := providerexecution.ValidateServerResponseSuccess(response.StreamObservation); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, observation := range activity {
		if observation.Kind == ExecuteActivityKindTool && observation.ToolName == "write" {
			statuses = append(statuses, observation.ToolStatus)
		}
	}
	if strings.Join(statuses, ",") != "pending,running,completed" {
		t.Fatalf("tool activity %v", statuses)
	}
	var grants, completed int
	if err := h.db.QueryRow(`SELECT count(*),count(outcome) FROM provider_tool_grants`).Scan(&grants, &completed); err != nil || grants != 1 || completed != 1 {
		t.Fatalf("grants=%d completed=%d err=%v", grants, completed, err)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 1 || tools[0].Name != "write" || tools[0].Status != "completed" {
		t.Fatalf("unexpected projected tools %#v", tools)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, "binding-inv-run"); err != nil {
		t.Fatal(err)
	}
}

func TestStockPlanningProfileCannotWrite(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	_, response, err := h.run("session-ro", "op-ro", "inv-ro", h.planningRequest("inv-ro", "op-ro", "WRITE:forbidden.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(h.workspace, "forbidden.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a read-only profile wrote a file: %v", statErr)
	}
	var grants int
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("a denied tool received a grant: %d %v", grants, err)
	}
	if response.StreamObservation.Request == nil {
		t.Fatal("the denied request must still be proven")
	}
}

func TestStockContinuationReusesSessionAndSendsOnlyNewInput(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	first := h.planningRequest("inv-a", "op-a", "TEXT:first")
	first.KeepSession = true
	prepared, firstResponse, err := h.run("session-c", "op-a", "inv-a", first)
	if err != nil {
		t.Fatal(err)
	}
	// The first settlement is a prerequisite for reuse in canonical state, and
	// it is what records the request's terminal.
	h.settleSuccessfully("session-c", "op-a", "inv-a", firstResponse.StreamObservation.Request.Terminal)

	h.planningOwnerNext("session-c", "op-b", "inv-b")
	second := h.planningRequest("inv-b", "op-b", "TEXT:full-bootstrap-prompt")
	second.ProviderSessionID = prepared.ProviderSessionID
	second.OpenContinuationPrompt = openText("TEXT:second")
	next, err := h.service.Prepare(context.Background(), second)
	if err != nil {
		t.Fatal(err)
	}
	if next.ProviderSessionID != prepared.ProviderSessionID || next.Identity.ProfileID == prepared.Identity.ProfileID || next.Identity.RequestID == prepared.Identity.RequestID {
		t.Fatalf("reuse must keep the session and change profile and request: %#v %#v", prepared, next)
	}
	h.bindPlanning(next, "op-b", "inv-b")
	response, err := h.service.Execute(context.Background(), second)
	if err != nil {
		t.Fatal(err)
	}
	if response.OutputPreview != "second" {
		t.Fatalf("preview %q", response.OutputPreview)
	}
	calls := h.model.Calls()
	last := calls[len(calls)-1]
	if last.LastUser != "TEXT:second" || last.Messages <= calls[0].Messages {
		t.Fatalf("continuation did not extend the same history with only the new input: %#v", calls)
	}
	if !strings.Contains(strings.Join(last.System, "\n"), "PINNED SYSTEM inv-b") || strings.Contains(strings.Join(last.System, "\n"), "PINNED SYSTEM inv-a") {
		t.Fatalf("each request must run under its own pinned system: %#v", last.System)
	}
}

func TestStockUntrackedSessionIsNotContinued(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.planningOwner("session-u", "op-u", "inv-u")
	req := h.planningRequest("inv-u", "op-u", "TEXT:fresh")
	req.ProviderSessionID = "ses_00000000000000000000000000"
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.ProviderSessionID == req.ProviderSessionID {
		t.Fatalf("an unknown session must not be adopted: %#v", prepared)
	}
	if err := h.service.Discard(context.Background(), "inv-u"); err != nil {
		t.Fatal(err)
	}
}

func TestStockCancellationInterruptsOnlyThisRequestAndIsProven(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	req := h.planningRequest("inv-cancel", "op-cancel", "SLEEP:30 TEXT:late")
	h.planningOwner("session-x", "op-cancel", "inv-cancel")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindPlanning(prepared, "op-cancel", "inv-cancel")
	started := make(chan struct{})
	req.OnInvocationStarted = func() { close(started) }
	done := make(chan struct{})
	var response ExecuteResponse
	var execErr error
	go func() {
		defer close(done)
		response, execErr = h.service.Execute(context.Background(), req)
	}()
	<-started
	time.Sleep(500 * time.Millisecond)
	if err := h.service.Cancel(context.Background(), "op-cancel"); err != nil {
		t.Fatal(err)
	}
	<-done
	if !errors.Is(execErr, context.Canceled) {
		t.Fatalf("cancelled request must report cancellation: %v", execErr)
	}
	observation := response.StreamObservation
	if observation.Request == nil || observation.Request.Terminal.Outcome != providerexecution.RequestOutcomeInterrupted || !observation.Cancelled {
		t.Fatalf("cancellation is not proven by interrupted evidence: %#v", observation.Request)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, "binding-inv-cancel"); err != nil {
		t.Fatal(err)
	}
}

func TestStockSilentRequestIsInterruptedAtItsLimit(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	req := h.planningRequest("inv-quiet", "op-quiet", "SLEEP:30 TEXT:late")
	req.FirstEventTimeout, req.StreamInactivityTimeout = 5*time.Second, 5*time.Second
	_, response, err := h.run("session-q", "op-quiet", "inv-quiet", req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a silent request must time out: %v", err)
	}
	if !response.StreamObservation.TimedOut || response.StreamObservation.Request.Terminal.Outcome != providerexecution.RequestOutcomeInterrupted {
		t.Fatalf("timeout is not proven by interrupted evidence: %#v", response.StreamObservation.Request)
	}
}

// A command sends no events while it runs, but it is not silence: the request
// lasts as long as the command's own timeout allows.
func TestStockCommandLongerThanTheSilenceLimitCompletes(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	h.runOwner("attempt-long", "inv-long")
	req := h.builderRequest("inv-long", "attempt-long", fakeToolScript(fakeToolCall{"shell", map[string]any{"command": "sleep 6; echo finished", "timeout": 30000}}))
	req.StreamInactivityTimeout = 2 * time.Second
	// Heartbeats arrive before the result, as they do for a command that
	// outlasts the plugin's five-minute fetch limit.
	h.service.requests.gateway.heartbeat = 500 * time.Millisecond
	h.guardianRecorder(&req, "attempt-long", "inv-long")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-long", "inv-long")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("a running command was taken for silence: %v", err)
	}
	if response.Outcome.State != "success" {
		t.Fatalf("request outcome %#v", response.Outcome)
	}
	calls := h.model.Calls()
	if results := calls[len(calls)-1].ToolResults; len(results) != 1 || results[0] != "finished\n" {
		t.Fatalf("the model was shown %q", results)
	}
}

func openText(text string) func(context.Context) (io.ReadCloser, error) {
	return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(text)), nil }
}

func TestStockManagedCommandRunsUnderTheGuardianAndIsClaimed(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	h.runOwner("attempt-sh", "inv-sh")
	command := "echo guarded > guarded.txt && pwd"
	req := h.builderRequest("inv-sh", "attempt-sh", "SHELL64:"+base64.StdEncoding.EncodeToString([]byte(command)))
	ordinals := h.guardianRecorder(&req, "attempt-sh", "inv-sh")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-sh", "inv-sh")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(h.workspace, "guarded.txt")); err != nil || string(raw) != "guarded\n" {
		t.Fatalf("guarded command effect: %q %v", raw, err)
	}
	if len(*ordinals) != 1 || (*ordinals)[0] != 1 {
		t.Fatalf("guardian ownership ordinals %v", *ordinals)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 1 || tools[0].Name != "shell" || tools[0].Status != "completed" {
		for _, call := range h.model.Calls() {
			t.Logf("fixture model tool results: %v", call.ToolResults)
		}
		t.Fatalf("unexpected projected tools %#v", tools)
	}
	var completed int
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_command_calls WHERE guard_id IS NOT NULL AND completed_at IS NOT NULL`).Scan(&completed); err != nil || completed != 1 {
		t.Fatalf("completed command claims %d %v", completed, err)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, "binding-inv-sh"); err != nil {
		t.Fatal(err)
	}
	if err := providerexecution.ValidateServerResponseSuccess(response.StreamObservation); err != nil {
		t.Fatal(err)
	}
}

func TestStockUnavailableModelFailureIsProvenWithStructuredError(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	req := h.planningRequest("inv-bad", "op-bad", "TEXT:x")
	req.Model = "fixture/missing"
	_, response, err := h.run("session-bad", "op-bad", "inv-bad", req)
	if err != nil {
		t.Fatal(err)
	}
	observation := response.StreamObservation
	if observation.Request.Terminal.Outcome != providerexecution.RequestOutcomeFailed || !observation.ProviderErrorPresent || !strings.Contains(observation.ProviderError, "fixture/missing") {
		t.Fatalf("provider failure is not carried as structured evidence: %#v", observation)
	}
	if err := providerexecution.ValidateServerResponseSuccess(observation); err == nil {
		t.Fatal("a failed request must not validate as a successful response")
	}
	if response.Outcome.State != "failed" || !strings.Contains(response.Outcome.FailureText, "fixture/missing") {
		t.Fatalf("outcome %#v", response.Outcome)
	}
	if calls := h.model.Calls(); len(calls) != 0 {
		t.Fatalf("an unavailable model reached the provider: %#v", calls)
	}
}

// TestStockProviderErrorTypesAreClassifiedExactly proves the Kingdom code for
// each provider rejection follows the structured error type OpenCode reports.
func TestStockProviderErrorTypesAreClassifiedExactly(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	for i, tt := range []struct{ reject, errorType, reason string }{
		{reject: "content_policy_violation", errorType: "provider.content-filter", reason: "llm_content_filtered"},
		{reject: "invalid_api_key:401", errorType: "provider.auth", reason: "llm_authentication_failed"},
		{reject: "insufficient_quota:429", errorType: "provider.quota", reason: "llm_usage_limit_reached"},
	} {
		t.Run(tt.reject, func(t *testing.T) {
			id := fmt.Sprintf("reject-%d", i)
			_, response, err := h.run("session-"+id, "op-"+id, "inv-"+id, h.planningRequest("inv-"+id, "op-"+id, "REJECT:"+tt.reject))
			if err != nil {
				t.Fatal(err)
			}
			observation := response.StreamObservation
			if observation.ProviderErrorCode != tt.errorType || observation.MeaningfulProgress {
				t.Fatalf("provider error type=%q progress=%t, want %q without progress", observation.ProviderErrorCode, observation.MeaningfulProgress, tt.errorType)
			}
			if response.Outcome.State != "failed" || response.Outcome.ReasonCode != tt.reason {
				t.Fatalf("outcome %#v, want reason %q", response.Outcome, tt.reason)
			}
		})
	}
}

func TestStockCancellingOneRequestLeavesAConcurrentRequestUntouched(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	slow := h.planningRequest("inv-slow", "op-slow", "SLEEP:30 TEXT:slow")
	h.planningOwner("session-slow", "op-slow", "inv-slow")
	slowPrepared, err := h.service.Prepare(context.Background(), slow)
	if err != nil {
		t.Fatal(err)
	}
	h.bindPlanning(slowPrepared, "op-slow", "inv-slow")
	started := make(chan struct{})
	slow.OnInvocationStarted = func() { close(started) }
	type outcome struct {
		response ExecuteResponse
		err      error
	}
	slowDone := make(chan outcome, 1)
	go func() {
		response, err := h.service.Execute(context.Background(), slow)
		slowDone <- outcome{response, err}
	}()
	<-started

	_, fast, err := h.run("session-fast", "op-fast", "inv-fast", h.planningRequest("inv-fast", "op-fast", "TEXT:fast"))
	if err != nil || fast.OutputPreview != "fast" {
		t.Fatalf("a concurrent request was disturbed: %q %v", fast.OutputPreview, err)
	}
	if err := h.service.Cancel(context.Background(), "op-slow"); err != nil {
		t.Fatal(err)
	}
	slowResult := <-slowDone
	if !errors.Is(slowResult.err, context.Canceled) || slowResult.response.StreamObservation.Request.Terminal.Outcome != providerexecution.RequestOutcomeInterrupted {
		t.Fatalf("slow request %#v %v", slowResult.response.StreamObservation.Request, slowResult.err)
	}
	if fast.StreamObservation.Request.Terminal.Outcome != providerexecution.RequestOutcomeSucceeded {
		t.Fatal("the unrelated request did not complete")
	}
}

func TestStockPrepareRefusesWhatCannotBeProven(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.planningOwner("session-p", "op-p", "inv-p")
	for name, mutate := range map[string]func(*ExecuteRequest){
		"relative workspace": func(r *ExecuteRequest) { r.WorkspacePath = "relative" },
		"no system":          func(r *ExecuteRequest) { r.System = " " },
		"no agent":           func(r *ExecuteRequest) { r.Agent = "" },
		"malformed model":    func(r *ExecuteRequest) { r.Model = "no-provider" },
	} {
		t.Run(name, func(t *testing.T) {
			req := h.planningRequest("inv-p", "op-p", "TEXT:x")
			mutate(&req)
			if _, err := h.service.Prepare(context.Background(), req); err == nil {
				t.Fatal("prepared an unprovable request")
			}
		})
	}
	req := h.planningRequest("inv-p", "op-p", "TEXT:x")
	if _, err := h.service.Prepare(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.Prepare(context.Background(), req); err == nil {
		t.Fatal("prepared the same invocation twice")
	}
	if _, err := h.service.Execute(context.Background(), h.planningRequest("inv-unprepared", "op-x", "TEXT:x")); err == nil {
		t.Fatal("executed an unprepared invocation")
	}
}

// OpenCode files its worktree removal as an edit, which a builder may make, so
// only the managed server's own tool set keeps it out of reach.
func TestStockUnavailableToolCallIsHarmlessAndStillProven(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.runOwner("attempt-tool", "inv-tool")
	req := h.builderRequest("inv-tool", "attempt-tool", "TOOL:opencode_worktree_remove")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-tool", "inv-tool")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 1 || tools[0].Name != "opencode_worktree_remove" || tools[0].Status != "error" {
		t.Fatalf("a call to a tool outside the profile must fail: %#v", tools)
	}
	if offered := h.model.Calls()[0].Tools; strings.Join(offered, ",") != "edit,glob,grep,page_click,page_console,page_open,page_press,page_read,page_resize,page_snapshot,page_type,read,shell,showcase_publish,websearch,write" {
		t.Fatalf("a builder profile must be offered only its own tools: %v", offered)
	}
	var grants int
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("a refused tool received a grant: %d %v", grants, err)
	}
	if err := providerexecution.ValidateServerResponseSuccess(response.StreamObservation); err != nil {
		t.Fatal(err)
	}
}

func TestStockPlanningProfileIsOfferedItsTools(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	if _, _, err := h.run("session-tools", "op-tools", "inv-tools", h.planningRequest("inv-tools", "op-tools", "TEXT:x")); err != nil {
		t.Fatal(err)
	}
	if offered := h.model.Calls()[0].Tools; strings.Join(offered, ",") != "glob,grep,page_click,page_console,page_open,page_press,page_read,page_resize,page_snapshot,page_type,read,run_list,run_open,showcase_publish,websearch" {
		t.Fatalf("a planning profile must be offered only read tools, showcases and the run and page tools: %v", offered)
	}
}

func TestStockReviewerIsOfferedReadAndPageTools(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	req := h.planningRequest("inv-review", "op-review", "TEXT:x")
	req.Agent = "reviewer"
	if _, _, err := h.run("session-review", "op-review", "inv-review", req); err != nil {
		t.Fatal(err)
	}
	if offered := h.model.Calls()[0].Tools; strings.Join(offered, ",") != "glob,grep,page_click,page_console,page_open,page_press,page_read,page_resize,page_snapshot,page_type,read,websearch" {
		t.Fatalf("a reviewer must be offered only read and page tools: %v", offered)
	}
}

// A planner chat that is Off is offered no web search.
func TestStockRequestIsOfferedNoSearchWhenOff(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	stamp := h.now.Format(time.RFC3339Nano)
	h.exec(`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,internet_access,created_at,updated_at) VALUES('session-off','Plan','custom','active','processing',?,'{}','off',?,?)`, h.workspace, stamp, stamp)
	if _, _, err := h.run("session-off", "op-off", "inv-off", h.planningRequest("inv-off", "op-off", "TEXT:x")); err != nil {
		t.Fatal(err)
	}
	if offered := h.model.Calls()[0].Tools; slices.Contains(offered, "websearch") || !slices.Contains(offered, "read") {
		t.Fatalf("an Off planner chat was offered %v", offered)
	}
}

func TestStockPlanningSearchToolsAreAdmittedAndReturnMatches(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"glob", "grep"} {
		t.Run(tool, func(t *testing.T) {
			h := newStockHarness(t)
			if err := os.WriteFile(filepath.Join(h.workspace, "found.txt"), []byte("search-needle\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, response, err := h.run("session-search", "op-search", "inv-search", h.planningRequest("inv-search", "op-search", "SEARCH:"+tool))
			if err != nil {
				t.Fatal(err)
			}
			tools := response.StreamObservation.Request.Terminal.Tools
			if len(tools) != 1 || tools[0].Name != tool || tools[0].Status != "completed" {
				t.Fatalf("search failed: %#v", tools)
			}
			calls := h.model.Calls()
			if len(calls) != 2 || !strings.Contains(strings.Join(calls[1].ToolResults, "\n"), "found.txt") {
				t.Fatalf("model did not receive search match: %#v", calls)
			}
			var grants, completed int
			if err := h.db.QueryRow(`SELECT count(*),count(outcome) FROM provider_tool_grants WHERE tool=?`, tool).Scan(&grants, &completed); err != nil || grants != 1 || completed != 1 {
				t.Fatalf("search admission and receipt: grants=%d completed=%d err=%v", grants, completed, err)
			}
		})
	}
}

func TestStockPlanningReadLoadsNestedInstructionsDuringItsStep(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	directory := filepath.Join(h.workspace, "nested")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "AGENTS.md"), []byte("# Nested Instructions\nUse nested-instruction-marker when discussing this package.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "source.txt"), []byte("nested-source-marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, response, err := h.run("session-instructions", "op-instructions", "inv-instructions", h.planningRequest("inv-instructions", "op-instructions", "READ:nested/source.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if response.Outcome.State != "success" || response.OutputPreview != "DONE" {
		t.Fatalf("reply did not complete: %#v", response.Outcome)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 1 || tools[0].Name != "read" || tools[0].Status != "completed" {
		t.Fatalf("read did not complete: %#v", tools)
	}
	calls := h.model.Calls()
	if len(calls) != 2 || !strings.Contains(calls[1].LastUser, "nested-instruction-marker") || !strings.Contains(strings.Join(calls[1].ToolResults, "\n"), "nested-source-marker") {
		t.Fatalf("model did not receive instructions and read content: %#v", calls)
	}
	var sawInstruction bool
	for _, content := range response.StreamObservation.StagedDiagnosticContent {
		reader, err := content.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"session.synthetic"`) && strings.Contains(string(raw), "nested-instruction-marker") {
			var events []struct {
				Type string `json:"type"`
				Data struct {
					AssistantMessageID string `json:"assistantMessageID"`
					Text               string `json:"text"`
				} `json:"data"`
			}
			if err := json.Unmarshal(raw, &events); err != nil {
				t.Fatal(err)
			}
			active := map[string]bool{}
			for _, event := range events {
				switch event.Type {
				case "session.step.started":
					active[event.Data.AssistantMessageID] = true
				case "session.step.ended", "session.step.failed":
					delete(active, event.Data.AssistantMessageID)
				case "session.synthetic":
					if strings.Contains(event.Data.Text, "nested-instruction-marker") && len(active) > 0 {
						sawInstruction = true
					}
				}
			}
		}
	}
	if !sawInstruction {
		t.Fatal("stock did not emit an instruction-loading synthetic event during an active step")
	}
}

func TestStockCommandRunsInNestedWorkspaceDirectory(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	directory := filepath.Join(h.workspace, "packages", "app")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	h.runOwner("attempt-nested", "inv-nested")
	req := h.builderRequest("inv-nested", "attempt-nested", "SHELL64:"+base64.StdEncoding.EncodeToString([]byte("pwd; touch nested.txt"))+" WORKDIR:packages/app")
	ordinals := h.guardianRecorder(&req, "attempt-nested", "inv-nested")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-nested", "inv-nested")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 1 || tools[0].Name != "shell" || tools[0].Status != "completed" || len(*ordinals) != 1 {
		for _, call := range h.model.Calls() {
			t.Logf("fixture model tool results: %v", call.ToolResults)
		}
		t.Fatalf("unproven command: tools=%#v ordinals=%v", tools, *ordinals)
	}
	if _, err := os.Stat(filepath.Join(directory, "nested.txt")); err != nil {
		t.Fatalf("nested command did not run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.workspace, "nested.txt")); !os.IsNotExist(err) {
		t.Fatalf("command ran at workspace root: %v", err)
	}
	calls := h.model.Calls()
	if len(calls) != 2 || !strings.Contains(strings.Join(calls[1].ToolResults, "\n"), directory) {
		t.Fatalf("nested cwd was not returned: %#v", calls)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, "binding-inv-nested"); err != nil {
		t.Fatal(err)
	}
}

func TestStockRequestOutlivingTheSettleLimitStillSettles(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.requests.settleLimit = 3 * time.Second
	_, response, err := h.run("session-long", "op-long", "inv-long", h.planningRequest("inv-long", "op-long", "SLEEP:6 TEXT:late"))
	if err != nil {
		t.Fatalf("a request that runs longer than the settle limit must still complete: %v", err)
	}
	if response.OutputPreview != "late" || response.StreamObservation.Request.Terminal.Outcome != providerexecution.RequestOutcomeSucceeded {
		t.Fatalf("response %q %#v", response.OutputPreview, response.StreamObservation.Request)
	}
}

func TestStockRequestCancelledBeforeDispatchIsAbandonedAndSettleable(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	req := h.planningRequest("inv-early", "op-early", "TEXT:never sent")
	h.planningOwner("session-early", "op-early", "inv-early")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindPlanning(prepared, "op-early", "inv-early")
	if err := h.service.Cancel(context.Background(), "op-early"); err != nil {
		t.Fatal(err)
	}
	response, err := h.service.Execute(context.Background(), req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a request cancelled before dispatch must report cancellation: %v", err)
	}
	observation := response.StreamObservation
	if observation.Request == nil || observation.Request.Terminal.Outcome != providerexecution.RequestOutcomeFailed || !observation.Cancelled || response.Outcome.State != "cancelled" {
		t.Fatalf("an undispatched request is not settleable: %#v %#v", observation.Request, response.Outcome)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, "binding-inv-early"); err != nil {
		t.Fatal(err)
	}
	if err := observation.ReleaseContent(); err != nil {
		t.Fatal(err)
	}
}

func TestStockConcurrentRequestsRunInTheirOwnWorkspaces(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	const requests = 4
	directories := make([]string, requests)
	prepared := make([]Prepared, requests)
	reqs := make([]ExecuteRequest, requests)
	for i := range directories {
		directory, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		directories[i] = directory
		attempt, invocation := fmt.Sprintf("attempt-%d", i), fmt.Sprintf("inv-%d", i)
		h.runOwner(attempt, invocation)
		reqs[i] = h.builderRequest(invocation, attempt, "WRITE:created.txt")
		reqs[i].WorkspacePath = directory
	}
	var wg sync.WaitGroup
	errs := make([]error, requests)
	for i := range reqs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if prepared[i], err = h.service.Prepare(context.Background(), reqs[i]); err != nil {
				errs[i] = err
			}
		}()
	}
	wg.Wait()
	for i := range reqs {
		if errs[i] != nil {
			t.Fatalf("prepare in a workspace other than the server's: %v", errs[i])
		}
		h.bindRun(prepared[i], fmt.Sprintf("attempt-%d", i), fmt.Sprintf("inv-%d", i))
	}
	for i := range reqs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.service.Execute(context.Background(), reqs[i])
		}()
	}
	wg.Wait()
	for i, directory := range directories {
		if errs[i] != nil {
			t.Fatalf("execute %d: %v", i, errs[i])
		}
		if raw, err := os.ReadFile(filepath.Join(directory, "created.txt")); err != nil || string(raw) != "hello\n" {
			t.Fatalf("workspace %d did not receive its own write: %q %v", i, raw, err)
		}
	}
	if _, err := os.Stat(filepath.Join(h.workspace, "created.txt")); err == nil {
		t.Fatal("a request wrote outside its own workspace")
	}
}

func TestStockCommandOutsideTheWorkspaceIsRefusedWithTheDirectoryToUse(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.runOwner("attempt-wd", "inv-wd")
	command := "touch escaped.txt"
	elsewhere := t.TempDir()
	req := h.builderRequest("inv-wd", "attempt-wd", "SHELL64:"+base64.StdEncoding.EncodeToString([]byte(command))+" WORKDIR:"+elsewhere)
	h.guardianRecorder(&req, "attempt-wd", "inv-wd")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-wd", "inv-wd")
	if _, err := h.service.Execute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(elsewhere, "escaped.txt")); statErr == nil {
		t.Fatal("a command ran outside its workspace")
	}
	var claims int
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&claims); err != nil || claims != 0 {
		t.Fatalf("a refused command was claimed: %d %v", claims, err)
	}
	var refusals []string
	for _, call := range h.model.Calls() {
		for _, result := range call.ToolResults {
			if strings.Contains(result, "is outside the workspace") {
				refusals = append(refusals, result)
			}
		}
	}
	if len(refusals) == 0 || !strings.Contains(refusals[0], h.workspace) {
		t.Fatalf("the refusal must name the directory to use, got %q", refusals)
	}
}

func TestStockRequestWhoseAdmissionClosedBeforeDispatchSettlesAsCancelled(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	req := h.planningRequest("inv-race", "op-race", "TEXT:never sent")
	h.planningOwner("session-race", "op-race", "inv-race")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindPlanning(prepared, "op-race", "inv-race")
	// An operator cancellation closes admission before it publishes the stop.
	if err := providerrequest.NewAuthority(h.db, nil).CloseAdmission(context.Background(), prepared.Identity); err != nil {
		t.Fatal(err)
	}
	response, err := h.service.Execute(context.Background(), req)
	if err == nil || response.Outcome.State != "cancelled" || !response.StreamObservation.Cancelled {
		t.Fatalf("a dispatch closed by cancellation must settle as cancelled: err=%v outcome=%#v", err, response.Outcome)
	}
	if err := response.StreamObservation.ReleaseContent(); err != nil {
		t.Fatal(err)
	}
}

func TestStockServerInstanceIsRecordedWhileRunningAndClosedWhenStopped(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	ctx := context.Background()
	if _, err := h.service.Client(ctx); err != nil {
		t.Fatal(err)
	}
	instances, err := providerrequest.OpenServerInstances(ctx, h.db)
	if err != nil || len(instances) != 1 || !strings.HasPrefix(instances[0].ID, "svc_") {
		t.Fatalf("a running server must be recorded: %#v %v", instances, err)
	}
	var ownership processguardian.Ownership
	if err := json.Unmarshal([]byte(instances[0].OwnershipJSON), &ownership); err != nil || ownership.GuardID != instances[0].GuardID || ownership.ChildPID == 0 || ownership.QuiescenceCapability != "" {
		t.Fatalf("the recorded ownership must identify the process and withhold the stop capability: %#v %v", ownership, err)
	}
	if err := h.service.Close(); err != nil {
		t.Fatal(err)
	}
	if open, err := providerrequest.OpenServerInstances(ctx, h.db); err != nil || len(open) != 0 {
		t.Fatalf("a stopped server must be closed: %#v %v", open, err)
	}
	var basis string
	if err := h.db.QueryRow(`SELECT quiescence_basis FROM provider_server_instances WHERE instance_id=?`, instances[0].ID).Scan(&basis); err != nil || basis != string(providerrequest.ClosedByGuardian) {
		t.Fatalf("closure basis %q %v", basis, err)
	}
	evidence, err := os.ReadDir(filepath.Join(h.service.guardianRoot, "provider-process-guards", "quiescence"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(evidence) != 0 {
		t.Fatalf("the evidence that proved the stop must be removed once recorded: %d files", len(evidence))
	}
}

func TestStockAgentThatIsNotAKingdomProfileCannotRunTools(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	ctx := context.Background()
	client, err := h.service.Client(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, _ := randomID("ses_")
	messageID, _ := randomID("msg_")
	if err := client.CreateSession(ctx, h.workspace, SessionSpec{ID: sessionID, Title: "unmanaged", Agent: "build", Model: ModelRef{ProviderID: "fixture", ID: "scripted"}}); err != nil {
		t.Fatal(err)
	}
	if err := client.Prompt(ctx, h.workspace, sessionID, messageID, "WRITE:unmanaged.txt"); err != nil {
		t.Fatal(err)
	}
	if err := client.Wait(ctx, h.workspace, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(h.workspace, "unmanaged.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("an unmanaged agent wrote a file: %v", statErr)
	}
	var refused bool
	for _, call := range h.model.Calls() {
		for _, result := range call.ToolResults {
			refused = refused || strings.Contains(result, "Only Kingdom request profiles may run tools")
		}
	}
	if !refused {
		t.Fatalf("the write was not refused by Kingdom: %#v", h.model.Calls())
	}
}

func TestStockAgentIsToldHowItsCommandEnded(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	shell := &scriptedTools{stockHarness: h, workspace: h.workspace}
	for _, tc := range []struct {
		name, command string
		timeout       int
		want          string
	}{
		{name: "success", command: "echo started", timeout: 20000, want: "started\n"},
		{name: "exit code without output", command: "exit 3", timeout: 20000, want: "Exited with code 3."},
		{name: "timeout", command: "echo started; sleep 60", timeout: 3000, want: "started\n\nTimed out after 3 s and was stopped. The output may be incomplete. Use a larger timeout if the command needs more time."},
		{name: "leftover process", command: "echo started; sleep 60 &", timeout: 20000, want: "started\n\nExited with code 0. Processes it left running were stopped."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shell.call(t, fakeToolCall{"shell", map[string]any{"command": tc.command, "timeout": tc.timeout}})[0]; got != tc.want {
				t.Fatalf("the model was shown %q, want %q", got, tc.want)
			}
		})
	}
}

// A command that returned no longer holds the request: quiet afterwards is
// silence again.
func TestStockQuietAfterACommandIsSilence(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	h.runOwner("attempt-after", "inv-after")
	req := h.builderRequest("inv-after", "attempt-after", fakeToolScript(fakeToolCall{"shell", map[string]any{"command": "true"}})+" PAUSE_AFTER_TOOL:30")
	req.StreamInactivityTimeout = 2 * time.Second
	h.guardianRecorder(&req, "attempt-after", "inv-after")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-after", "inv-after")
	response, err := h.service.Execute(context.Background(), req)
	if !errors.Is(err, context.DeadlineExceeded) || !response.StreamObservation.TimedOut {
		t.Fatalf("a request quiet after its command returned must time out: %v", err)
	}
}

// The agent is told how Kingdom runs commands, not OpenCode's own rules, and a
// field the tool does not know is dropped rather than refused.
func TestStockShellToolStatesKingdomsRules(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	h.runOwner("attempt-rules", "inv-rules")
	req := h.builderRequest("inv-rules", "attempt-rules", fakeToolScript(fakeToolCall{"shell", map[string]any{"command": "echo ran", "description": "an extra field"}}))
	h.guardianRecorder(&req, "attempt-rules", "inv-rules")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-rules", "inv-rules")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil || response.Outcome.State != "success" {
		t.Fatalf("outcome %#v error %v", response.Outcome, err)
	}
	calls := h.model.Calls()
	shell := calls[0].Definitions["shell"]
	for _, rule := range []string{"stopped when its timeout passes", "The default is 2 minutes", "up to 2 hours", "There is no background mode", "cut off after 64 KB"} {
		if !strings.Contains(shell.Description, rule) {
			t.Errorf("the shell tool does not say %q: %s", rule, shell.Description)
		}
	}
	if strings.Contains(shell.Description, "move to the background") {
		t.Errorf("the shell tool still states OpenCode's background rule: %s", shell.Description)
	}
	var parameters struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(shell.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	var names []string
	for name := range parameters.Properties {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"command", "timeout", "workdir"}) {
		t.Fatalf("the shell tool offers %v", names)
	}
	if timeout := parameters.Properties["timeout"].Description; !strings.Contains(timeout, "7200000") || strings.Contains(timeout, "10 minutes") {
		t.Fatalf("timeout field: %s", timeout)
	}
	if results := calls[len(calls)-1].ToolResults; len(results) != 1 || results[0] != "ran\n" {
		t.Fatalf("the model was shown %q", results)
	}
	var input string
	if err := h.db.QueryRow(`SELECT input_json FROM provider_command_calls`).Scan(&input); err != nil || strings.Contains(input, "description") {
		t.Fatalf("claimed input %s %v", input, err)
	}
}
