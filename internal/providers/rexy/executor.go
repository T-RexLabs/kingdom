package rexy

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

type Executor struct {
	managed   *ManagedClient
	binary    string
	model     string
	authority *providerrequest.Authority
	workflow  bool

	activeTurns
}

const AdvisorInstanceID = "rexy-architecture-advisor"

// NewPlanner creates the tool-free executor for canonical planning turns.
func NewPlanner(binary, model string, authority *providerrequest.Authority) *Executor {
	return &Executor{binary: binary, model: model, authority: authority}
}

// NewArchitectureAdvisor creates a provider for fresh tool-free advisor turns.
func NewArchitectureAdvisor(binary, model string, authority *providerrequest.Authority) *Executor {
	return &Executor{binary: binary, model: model, authority: authority, workflow: true}
}

var _ provider.Provider = (*Executor)(nil)

// SupportsConsultationRole reports which workflow roles the tool-free executor accepts.
func SupportsConsultationRole(role string) bool {
	switch role {
	case "architecture-advisor", "risk-advisor", "systems-advisor", "usability-advisor":
		return true
	default:
		return false
	}
}

func (e *Executor) Prepare(_ context.Context, req provider.ExecuteRequest) (provider.Prepared, error) {
	profile, instance := "planning-assistant", "rexy-planner"
	validRole := req.Agent == "planning-assistant"
	if e.workflow {
		profile, instance = "consultation", AdvisorInstanceID
		validRole = SupportsConsultationRole(req.Agent)
		if e.model == "" || req.Model != e.model || req.Variant != "" {
			return provider.Prepared{}, fmt.Errorf("Rexy advisor requires its configured model and no variant")
		}
	}
	if req.InvocationID == "" || req.AttemptID == "" || !validRole ||
		!req.ForceNewSession || req.ProviderSessionID != "" || req.OpenPrompt == nil || req.ResumeFrom != nil ||
		req.OnCommandGuardianOwnership != nil || req.OnCommandGuardianQuiescence != nil {
		return provider.Prepared{}, fmt.Errorf("Rexy requires a fresh %s request", profile)
	}
	if !filepath.IsAbs(req.WorkspacePath) {
		return provider.Prepared{}, fmt.Errorf("planning workspace path must be absolute")
	}
	generation, profileID := req.InvocationID, "tool-free"
	if e.managed != nil {
		generation = e.managed.generation
		profileID = "managed-planner-" + e.managed.connection + "-" + req.InvocationID
	}
	session := "rexy_" + req.InvocationID
	identity := providerexecution.RequestIdentity{
		InstanceID: instance,
		Generation: generation,
		Location:   filepath.Clean(req.WorkspacePath),
		SessionID:  session,
		ProfileID:  profileID,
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
		defer finish(nil)
		ctx = turnCtx
	}
	turn, err := rexyTurnInput(ctx, req, e.model)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	if e.managed != nil {
		return e.planManaged(ctx, req, prepared, turn)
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
