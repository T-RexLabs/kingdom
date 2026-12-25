package rexy

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
)

type Executor struct {
	binary    string
	model     string
	authority *providerrequest.Authority
	workflow  bool

	mu     sync.Mutex
	active map[string]activeTurn
}

const AdvisorInstanceID = "rexy-architecture-advisor"

// NewPlanner creates the tool-free executor for canonical planning turns.
func NewPlanner(binary, model string, authority *providerrequest.Authority) *Executor {
	return &Executor{binary: binary, model: model, authority: authority}
}

// NewArchitectureAdvisor creates a provider for fresh tool-free advisor turns.
func NewArchitectureAdvisor(binary, model string, authority *providerrequest.Authority) *Executor {
	return &Executor{binary: binary, model: model, authority: authority, workflow: true, active: make(map[string]activeTurn)}
}

var _ provider.Provider = (*Executor)(nil)

func (e *Executor) Prepare(_ context.Context, req provider.ExecuteRequest) (provider.Prepared, error) {
	agent, instance := "planning-assistant", "rexy-planner"
	if e.workflow {
		agent, instance = "architecture-advisor", AdvisorInstanceID
		if e.model == "" || req.Model != e.model || req.Variant != "" {
			return provider.Prepared{}, fmt.Errorf("Rexy advisor requires its configured model and no variant")
		}
	}
	if req.InvocationID == "" || req.AttemptID == "" || req.Agent != agent ||
		!req.ForceNewSession || req.ProviderSessionID != "" || req.OpenPrompt == nil || req.ResumeFrom != nil ||
		req.OnCommandGuardianOwnership != nil || req.OnCommandGuardianQuiescence != nil {
		return provider.Prepared{}, fmt.Errorf("Rexy requires a fresh, tool-free %s request", agent)
	}
	if !filepath.IsAbs(req.WorkspacePath) {
		return provider.Prepared{}, fmt.Errorf("planning workspace path must be absolute")
	}
	session := "rexy_" + req.InvocationID
	identity := providerexecution.RequestIdentity{
		InstanceID: instance,
		Generation: req.InvocationID,
		Location:   filepath.Clean(req.WorkspacePath),
		SessionID:  session,
		ProfileID:  "tool-free",
		RequestID:  req.InvocationID,
	}
	return provider.Prepared{ProviderSessionID: session, Identity: identity}, identity.Validate()
}

func (e *Executor) Discard(context.Context, string) error {
	// Prepare does not open a session or start a process.
	return nil
}

func (e *Executor) Execute(ctx context.Context, req provider.ExecuteRequest) (provider.ExecuteResponse, error) {
	prepared, err := e.Prepare(ctx, req)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	if e.workflow {
		turnCtx, finish, err := e.trackTurn(ctx, req.AttemptID)
		if err != nil {
			return provider.ExecuteResponse{}, err
		}
		defer finish()
		ctx = turnCtx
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
