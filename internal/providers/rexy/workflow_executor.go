package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
	"kingdom/internal/securefs"
)

const WorkflowInstanceID = "rexy-workflow"

// ErrWorkflowPathDenied marks intentional denial. Recursive searches omit
// denied entries, but fail without returning partial results on policy errors.
var ErrWorkflowPathDenied = provider.ErrWorkspacePathDenied

// WorkflowExecutor runs native workflow requests through Kingdom's authority.
type WorkflowExecutor struct {
	managed       *ManagedClient
	model         string
	authority     *providerrequest.Authority
	modelTurn     workflowModelTurn
	authorizePath func(ctx context.Context, req provider.ExecuteRequest, tool, path string) error
	shellRunner   workflowCommandRunner
	shellRoot     string
	activeTurns
}

// NewWorkflowExecutor requires host-prepared workspace access on each request.
// An optional extra path policy may only narrow that access.
func NewWorkflowExecutor(binary, model string, authority *providerrequest.Authority, authorizePath func(ctx context.Context, req provider.ExecuteRequest, tool, path string) error) *WorkflowExecutor {
	return &WorkflowExecutor{
		model:         model,
		authority:     authority,
		authorizePath: authorizePath,
		modelTurn: func(ctx context.Context, turn workflowTurn, progress func(string)) (workflowEvent, error) {
			return runWorkflowTurn(ctx, binary, turn, progress)
		},
	}
}

var _ provider.Provider = (*WorkflowExecutor)(nil)

// NewGuardedWorkflowExecutor adds shell using the host's sandbox and guardian.
func NewGuardedWorkflowExecutor(binary, model string, authority *providerrequest.Authority, authorizePath func(context.Context, provider.ExecuteRequest, string, string) error, shell WorkflowShell) *WorkflowExecutor {
	executor := NewWorkflowExecutor(binary, model, authority, authorizePath)
	executor.shellRunner = shell.Runner
	executor.shellRoot = shell.RuntimeRoot
	return executor
}

func (e *WorkflowExecutor) Prepare(_ context.Context, req provider.ExecuteRequest) (provider.Prepared, error) {
	if e.authority == nil || e.modelTurn == nil {
		return provider.Prepared{}, fmt.Errorf("Rexy workflow authority and model transport are required")
	}
	providerID := WorkflowModelProviderID
	if e.managed != nil {
		providerID = e.managed.backend
	}
	if strings.TrimSpace(e.model) == "" || req.Model != providerID+"/"+e.model || req.Variant != "" {
		return provider.Prepared{}, fmt.Errorf("Rexy workflow requires its configured model and no variant")
	}
	if req.AttemptID == "" || req.InvocationID == "" || req.Agent == "" || !filepath.IsAbs(req.WorkspacePath) {
		return provider.Prepared{}, fmt.Errorf("Rexy workflow requires an attempt, invocation, role, and absolute workspace path")
	}
	directory, err := os.Lstat(req.WorkspacePath)
	if err != nil {
		return provider.Prepared{}, fmt.Errorf("inspect Rexy workflow workspace: %w", err)
	}
	if err := req.WorkspaceAccess.Check(req, directory); err != nil {
		return provider.Prepared{}, err
	}
	profile := "workflow-files-v2"
	if e.shellRunner != nil {
		if !filepath.IsAbs(e.shellRoot) {
			return provider.Prepared{}, fmt.Errorf("Rexy guarded shell requires an absolute runtime root")
		}
		profile = "workflow-guarded-v1"
	}
	generation := req.InvocationID
	if e.managed != nil {
		profile += "-managed-" + e.managed.connection + "-"
		generation = e.managed.generation
	}
	session := "rexy_workflow_" + req.InvocationID
	if req.ResumeFrom == nil {
		if req.OpenPrompt == nil {
			return provider.Prepared{}, fmt.Errorf("Rexy workflow requires an initial prompt")
		}
		if !req.ForceNewSession || req.ProviderSessionID != "" || req.KeepSession {
			return provider.Prepared{}, fmt.Errorf("Rexy session reuse requires an exact checkpoint")
		}
	} else {
		source := req.ResumeFrom.Source
		if req.ForceNewSession || req.ProviderSessionID != "" || req.KeepSession || req.OpenContinuationPrompt == nil {
			return provider.Prepared{}, fmt.Errorf("Rexy resume requires a continuation prompt without another session selection")
		}
		sourceProfile := profile
		if e.managed != nil {
			sourceProfile += source.RequestID
		}
		if source.Validate() != nil || source.InstanceID != WorkflowInstanceID || source.ProfileID != sourceProfile || source.RequestID == req.InvocationID {
			return provider.Prepared{}, fmt.Errorf("Rexy resume requires the original session and profile")
		}
		session = source.SessionID
	}
	if e.managed != nil {
		profile += req.InvocationID
	}
	identity := providerexecution.RequestIdentity{
		InstanceID: WorkflowInstanceID,
		Generation: generation,
		Location:   filepath.Clean(req.WorkspacePath),
		SessionID:  session,
		ProfileID:  profile,
		RequestID:  req.InvocationID,
	}
	return provider.Prepared{ProviderSessionID: session, Identity: identity}, identity.Validate()
}

func (e *WorkflowExecutor) Discard(context.Context, string) error {
	// Prepare does not open a session or start a process.
	return nil
}

func (e *WorkflowExecutor) Execute(ctx context.Context, req provider.ExecuteRequest) (provider.ExecuteResponse, error) {
	response, err := e.executeRequest(ctx, req)
	// An exact continuation already owns work from the previous attempt.
	// Even a rejection before the first new tool must suppress fresh retries.
	if req.ResumeFrom != nil {
		response.StreamObservation.MeaningfulProgress = true
	}
	return response, err
}

func (e *WorkflowExecutor) executeRequest(ctx context.Context, req provider.ExecuteRequest) (provider.ExecuteResponse, error) {
	// Orchestration installs callbacks after binding the prepared identity.
	if e.shellRunner != nil && (req.OnCommandGuardianOwnership == nil || req.OnCommandGuardianQuiescence == nil) {
		return provider.ExecuteResponse{}, fmt.Errorf("Rexy guarded shell requires guardian callbacks")
	}
	prepared, err := e.Prepare(ctx, req)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	ctx, finish, err := e.trackTurn(ctx, req.AttemptID)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	var drainErr error
	defer func() { finish(drainErr) }()

	inputRequest := req
	if req.ResumeFrom != nil {
		inputRequest.OpenPrompt = req.OpenContinuationPrompt
	}
	input, err := rexyTurnInput(ctx, inputRequest, e.model)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	root, err := securefs.OpenRoot(prepared.Identity.Location)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	defer root.Close()
	directory, err := root.Stat()
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	if err := req.WorkspaceAccess.Check(req, directory); err != nil {
		return provider.ExecuteResponse{}, err
	}
	scope, err := e.authority.IssueWorkflowDispatch(ctx, prepared.Identity, req.AttemptID, "rexy", req.Agent, req.WorkspaceAccess.NodeClass())
	if err != nil {
		return provider.ExecuteResponse{}, err
	}

	var tools []providerexecution.RequestTool
	shell := workflowShellRequest{runner: e.shellRunner, runtimeRoot: e.shellRoot, owner: prepared.Identity.SessionID}
	run := func(ctx context.Context, call workflowCall) (string, bool, error) {
		var result workflowNativeResult
		var err error
		if call.Proposal.Name == "shell" {
			result, err = shell.run(ctx, e, req, prepared.Identity, call)
		} else {
			result, err = e.runFileTool(ctx, req, prepared.Identity, root, call)
		}
		if result.tool != nil {
			tools = append(tools, *result.tool)
		}
		return result.text, result.truncated, err
	}
	turn := workflowTurn{
		Invocation: input.Invocation,
		Model:      input.Model,
		System:     input.System,
		Tools: slices.DeleteFunc(workflowOffers(scope, e.shellRunner != nil), func(tool workflowTool) bool {
			return !req.WorkspaceAccess.AllowsTool(tool.Name)
		}),
	}
	cursor, runErr := e.workflowCursor(ctx, req, prepared.Identity, input, turn)
	var event workflowEvent
	if runErr == nil {
		journal := durableWorkflowJournal{authority: e.authority, identity: prepared.Identity, turn: turn}
		if e.managed != nil {
			event, runErr = e.managed.run(ctx, req, prepared.Identity, turn, cursor, run, journal)
		} else {
			event, runErr = runWorkflowLoop(ctx, turn, cursor, e.modelTurn, run, req.OnProgress, journal)
		}
	}
	if shell.retain {
		drainErr = fmt.Errorf("Rexy command tree is not proven stopped")
	}
	return e.settle(ctx, prepared, event, tools, runErr, &drainErr, &shell)
}

func workflowOffers(scope providerrequest.WorkflowDispatchScope, guardedShell bool) []workflowTool {
	switch scope.NodeClass {
	case workflow.NodeClassAdvisorConsultation, workflow.NodeClassAdvisorySynthesis,
		workflow.NodeClassPlanDrafting, workflow.NodeClassDelegatedExecution,
		workflow.NodeClassExecutionReview, workflow.NodeClassValidationGates, workflow.NodeClassOpenItems:
	default:
		return nil
	}
	ceiling := provider.WorkspaceTools(scope.Role)
	var offers []workflowTool
	for _, offer := range []workflowTool{workflowReadOffer(), workflowGlobOffer(), workflowGrepOffer(), workflowEditOffer()} {
		if slices.Contains(ceiling, offer.Name) {
			offers = append(offers, offer)
		}
	}
	if guardedShell && slices.Contains(ceiling, "shell") {
		offers = append(offers, workflowShellOffer())
	}
	return offers
}

func (e *WorkflowExecutor) checkToolPath(ctx context.Context, req provider.ExecuteRequest, tool, path string) error {
	if err := req.WorkspaceAccess.AuthorizePath(tool, path); err != nil {
		return err
	}
	if e.authorizePath != nil {
		return e.authorizePath(ctx, req, tool, path)
	}
	return nil
}

func (e *WorkflowExecutor) runFileTool(ctx context.Context, req provider.ExecuteRequest, identity providerexecution.RequestIdentity, root *securefs.Root, call workflowCall) (workflowNativeResult, error) {
	authorize := func(ctx context.Context, path string) error {
		return e.checkToolPath(ctx, req, call.Proposal.Name, path)
	}
	switch call.Proposal.Name {
	case "read":
		return readWorkflowFile(ctx, e.authority, identity, root, call, func(ctx context.Context, input workflowReadInput) error {
			return authorize(ctx, input.Path)
		})
	case "glob":
		return globWorkflowFiles(ctx, e.authority, identity, root, call, authorize)
	case "grep":
		return grepWorkflowFiles(ctx, e.authority, identity, root, call, authorize)
	case "edit":
		return editWorkflowFile(ctx, e.authority, identity, root, call, authorize)
	default:
		return workflowNativeResult{}, fmt.Errorf("unsupported Rexy file tool")
	}
}

func workflowReadOffer() workflowTool {
	return workflowTool{
		Name:        "read",
		Version:     "1",
		Description: "Read a UTF-8 text file at a workspace-relative path.",
		Arguments:   json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
	}
}

func (e *WorkflowExecutor) settle(ctx context.Context, prepared provider.Prepared, event workflowEvent, tools []providerexecution.RequestTool, runErr error, drainErr *error, shell *workflowShellRequest) (provider.ExecuteResponse, error) {
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := e.authority.CloseAdmission(settle, prepared.Identity); err != nil {
		*drainErr = errors.Join(*drainErr, err)
		return provider.ExecuteResponse{}, errors.Join(runErr, err)
	}
	if err := e.authority.RequireResourcesClosed(settle, prepared.Identity); err != nil {
		*drainErr = errors.Join(*drainErr, err)
		return provider.ExecuteResponse{}, errors.Join(runErr, err)
	}
	if *drainErr != nil {
		return provider.ExecuteResponse{}, errors.Join(runErr, *drainErr)
	}
	// An ambiguous command claim or receipt must keep scratch available to recovery.
	runErr = errors.Join(runErr, shell.release(ctx))
	if runErr == nil {
		runErr = ctx.Err()
	}

	if runErr == nil && (event.Text == nil || strings.TrimSpace(*event.Text) == "") {
		runErr = fmt.Errorf("Rexy workflow ended without an answer")
	}
	var reply rexyEvent
	if runErr == nil {
		reply = rexyEvent{Kind: event.Kind, Invocation: event.Invocation, ID: event.ID, Text: *event.Text}
	}
	response, err := rexyResponse(prepared, reply, runErr)
	if err != nil {
		return provider.ExecuteResponse{}, errors.Join(runErr, err)
	}
	observation := &response.StreamObservation
	terminal := &observation.Request.Terminal
	terminal.Tools = tools
	observation.ToolCalls = terminal.ToolCalls()
	// A retry starts a new conversation and loses the settled checkpoint.
	observation.MeaningfulProgress = terminal.Text != nil || len(terminal.Tools) > 0
	if err := e.authority.CheckTerminal(settle, prepared.Identity, *terminal); err != nil {
		return provider.ExecuteResponse{}, errors.Join(runErr, err, observation.ReleaseContent())
	}
	return response, runErr
}

// WithManagedClient uses the application-owned Rexy server for this executor.
func (e *WorkflowExecutor) WithManagedClient(client *ManagedClient) *WorkflowExecutor {
	e.managed = client
	return e
}
