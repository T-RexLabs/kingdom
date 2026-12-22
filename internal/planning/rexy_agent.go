package planning

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
)

// NewRexyAgent uses the same pinned prompts and settlement as OpenCode, but
// replays Kingdom's transcript instead of resuming a provider session.
func NewRexyAgent(binary, model string, authority *providerrequest.Authority) Agent {
	executor := &rexyExecutor{binary: binary, model: model, authority: authority}
	agent := NewOpenCodeAgent(executor, nil)
	agent.replayTranscript = true
	agent.backendEngine = "rexy"
	return agent
}

type rexyExecutor struct {
	binary    string
	model     string
	authority *providerrequest.Authority
}

func (e *rexyExecutor) Prepare(_ context.Context, req provider.ExecuteRequest) (provider.Prepared, error) {
	if req.InvocationID == "" || req.AttemptID == "" || req.Agent != "planning-assistant" ||
		!req.ForceNewSession || req.ProviderSessionID != "" || req.OpenPrompt == nil ||
		req.OnCommandGuardianOwnership != nil || req.OnCommandGuardianQuiescence != nil {
		return provider.Prepared{}, fmt.Errorf("Rexy requires a fresh, tool-free planning request")
	}
	if !filepath.IsAbs(req.WorkspacePath) {
		return provider.Prepared{}, fmt.Errorf("planning workspace path must be absolute")
	}
	session := "rexy_" + req.InvocationID
	identity := providerexecution.RequestIdentity{
		InstanceID: "rexy-planner",
		Generation: req.InvocationID,
		Location:   filepath.Clean(req.WorkspacePath),
		SessionID:  session,
		ProfileID:  "tool-free",
		RequestID:  req.InvocationID,
	}
	return provider.Prepared{ProviderSessionID: session, Identity: identity}, identity.Validate()
}

func (e *rexyExecutor) Discard(context.Context, string) error {
	// Prepare does not open a session or start a process.
	return nil
}

func (e *rexyExecutor) Execute(ctx context.Context, req provider.ExecuteRequest) (provider.ExecuteResponse, error) {
	prepared, err := e.Prepare(ctx, req)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	turn, err := rexyTurnInput(ctx, req, e.model)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	if err := e.authority.IssueDispatch(ctx, prepared.Identity); err != nil {
		return provider.ExecuteResponse{}, err
	}
	// Dispatch is durable in Kingdom, but Rexy does not report durable remote
	// acceptance. Do not treat the dispatch or process start as acceptance.
	reply, runErr := runRexyTurn(ctx, e.binary, turn, req.OnProgress)
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := e.authority.CloseAdmission(settle, prepared.Identity); err != nil {
		return provider.ExecuteResponse{}, errors.Join(runErr, err)
	}
	response, err := rexyResponse(prepared, reply, runErr)
	if err != nil {
		return provider.ExecuteResponse{}, errors.Join(runErr, err)
	}
	observation := response.StreamObservation
	if err := e.authority.CheckTerminal(settle, prepared.Identity, observation.Request.Terminal); err != nil {
		return provider.ExecuteResponse{}, errors.Join(runErr, err, observation.ReleaseContent())
	}
	return response, runErr
}

func rexyResponse(prepared provider.Prepared, reply rexyEvent, runErr error) (provider.ExecuteResponse, error) {
	id := prepared.Identity.RequestID
	terminal := providerexecution.RequestTerminal{Outcome: providerexecution.RequestOutcomeFailed}
	observation := providerexecution.InvocationStreamObservation{ProviderSessionID: prepared.ProviderSessionID}
	outcome := provider.ExecutionOutcome{State: "failed"}
	if errors.Is(runErr, context.Canceled) {
		terminal.Outcome = providerexecution.RequestOutcomeInterrupted
		observation.Cancelled = true
		outcome.State = "cancelled"
	}
	if errors.Is(runErr, context.DeadlineExceeded) {
		observation.TimedOut = true
	}
	evidence, err := stageRexyEvidence(id, reply, runErr == nil)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	terminal.Events, terminal.Messages = evidence.events.Reference, evidence.messages.Reference
	observation.DiagnosticContent = []providerexecution.ContentReference{terminal.Events}
	observation.StagedDiagnosticContent = []providerexecution.StagedContent{evidence.events}
	observation.ReleaseContent = evidence.release
	if runErr == nil {
		outcome.State = "success"
		terminal.Outcome = providerexecution.RequestOutcomeSucceeded
		terminal.AssistantMessageID, terminal.RawFinishReason, terminal.FinishReason = reply.ID, "stop", "stop"
		terminal.Text = &evidence.text.Reference
		observation.FinalTurnID, observation.RawFinishReason, observation.NormalizedFinishReason = reply.ID, "stop", "stop"
		observation.CanonicalTerminalTextRef = terminal.Text
		observation.StagedTerminalContent = &evidence.text
		observation.TerminalTextOpener = evidence.text.Open
	}
	observation.Request = &providerexecution.RequestObservation{Identity: prepared.Identity, Terminal: terminal}
	return provider.ExecuteResponse{
		Outcome:              outcome,
		ProviderSessionID:    prepared.ProviderSessionID,
		ProviderInvocationID: id,
		StreamObservation:    observation,
	}, nil
}

func rexyDraftDelta(previous, current string) (string, error) {
	delta, ok := strings.CutPrefix(current, previous)
	if !ok {
		return "", fmt.Errorf("Rexy rewrote previously streamed draft text")
	}
	return delta, nil
}
