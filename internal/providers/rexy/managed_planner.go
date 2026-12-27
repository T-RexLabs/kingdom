package rexy

import (
	"context"
	"fmt"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
	"kingdom/internal/securefs"
)

// NewManagedPlanner authorizes only read tools under the live planning owner.
func NewManagedPlanner(client *ManagedClient, model string, authority *providerrequest.Authority) *Executor {
	return &Executor{managed: client, model: model, authority: authority}
}

func (e *Executor) planManaged(ctx context.Context, req provider.ExecuteRequest, prepared provider.Prepared, input rexyTurn) (provider.ExecuteResponse, error) {
	offers := []workflowTool{workflowReadOffer(), workflowGlobOffer(), workflowGrepOffer()}
	access, err := provider.NewWorkspaceAccess(req, "planning", []string{"read", "glob", "grep"})
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	req.WorkspaceAccess = access
	root, err := securefs.OpenRoot(prepared.Identity.Location)
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	defer root.Close()
	directory, err := root.Stat()
	if err != nil {
		return provider.ExecuteResponse{}, err
	}
	if err = access.Check(req, directory); err != nil {
		return provider.ExecuteResponse{}, err
	}
	if err = e.authority.IssueDispatch(ctx, prepared.Identity); err != nil {
		return provider.ExecuteResponse{}, err
	}
	executor := WorkflowExecutor{authority: e.authority}
	var tools []providerexecution.RequestTool
	run := func(ctx context.Context, call workflowCall) (string, bool, error) {
		if !access.AllowsTool(call.Proposal.Name) {
			return "", false, fmt.Errorf("tool denied in planning")
		}
		result, err := executor.runFileTool(ctx, req, prepared.Identity, root, call)
		if result.tool != nil {
			tools = append(tools, *result.tool)
		}
		return result.text, result.truncated, err
	}
	turn := workflowTurn{Invocation: input.Invocation, System: input.System, Model: input.Model, Tools: offers}
	event, runErr := e.managed.run(ctx, req, prepared.Identity, turn, freshWorkflowCursor(input.Prompt), run, nil)
	var drainErr error
	return executor.settle(ctx, prepared, event, tools, runErr, &drainErr, &workflowShellRequest{})
}
