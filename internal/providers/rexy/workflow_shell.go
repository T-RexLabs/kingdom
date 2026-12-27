package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/guardedshell"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/execution/workspacepaths"
	"kingdom/internal/processguardian"
	"kingdom/internal/providers/provider"
)

const workflowShellTimeout = 2 * time.Minute

// WorkflowShell is supplied only by the host. A nil configuration keeps shell
// out of the workflow catalog, including for roles with a shell ceiling.
type WorkflowShell struct {
	RuntimeRoot string
	Runner      guardedshell.Runner
}

type workflowCommandRunner interface {
	Run(context.Context, guardedshell.ClaimedCommand) (guardedshell.Outcome, error)
}

type workflowShellRequest struct {
	runner      workflowCommandRunner
	runtimeRoot string
	owner       string
	scratch     string
	home        string
	retain      bool
}

func workflowShellOffer() workflowTool {
	return workflowTool{
		Name:        "shell",
		Version:     "1",
		Description: "Run a foreground shell command from the workspace root with a two-minute limit, subject to Kingdom sandbox policy.",
		Arguments:   json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
	}
}

func parseWorkflowCommand(call workflowCall) (string, error) {
	var line string
	if len(call.Proposal.Arguments) > 64<<10 || decodeWorkflowStrings(call.Proposal.Arguments, map[string]*string{"command": &line}) != nil || strings.TrimSpace(line) == "" || strings.ContainsRune(line, '\x00') {
		return "", fmt.Errorf("Rexy shell requires one bounded nonblank command")
	}
	return line, nil
}

func (s *workflowShellRequest) run(ctx context.Context, e *WorkflowExecutor, req provider.ExecuteRequest, identity providerexecution.RequestIdentity, call workflowCall) (workflowNativeResult, error) {
	line, err := parseWorkflowCommand(call)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := e.checkToolPath(ctx, req, "shell", "."); err != nil {
		return workflowNativeResult{}, err
	}
	workspace, err := workspacepaths.Directory(identity.Location, ".")
	if err != nil {
		return workflowNativeResult{}, err
	}
	directory, err := os.Lstat(workspace)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := req.WorkspaceAccess.Check(req, directory); err != nil {
		return workflowNativeResult{}, err
	}
	input, err := providerexecution.ToolInputDigests(call.Proposal.Arguments)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return workflowNativeResult{}, err
	}
	if s.scratch == "" {
		s.scratch, err = processguardian.CreateShellScratch(s.runtimeRoot, s.owner)
		if err != nil {
			return workflowNativeResult{}, err
		}
	}
	if s.home == "" {
		s.home, err = processguardian.CreateRequestHome(s.runtimeRoot, s.owner)
		if err != nil {
			return workflowNativeResult{}, err
		}
	}
	claim, err := e.authority.ClaimCommand(ctx, providerrequest.NativeCall{
		Identity:  identity,
		MessageID: call.messageID(),
		CallID:    call.callID(),
		Tool:      "shell",
		Input:     call.Proposal.Arguments,
	})
	if err != nil {
		return workflowNativeResult{}, err
	}
	if !claim.Execute {
		return workflowNativeResult{}, fmt.Errorf("Rexy shell claim is a replay; it will not run again")
	}

	out, runErr := s.runner.Run(ctx, guardedshell.ClaimedCommand{
		Identity:   identity,
		Claim:      claim,
		Line:       line,
		Directory:  workspace,
		Workspace:  workspace,
		Scratch:    s.scratch,
		Home:       s.home,
		Timeout:    workflowShellTimeout,
		Ownership:  req.OnCommandGuardianOwnership,
		Quiescence: req.OnCommandGuardianQuiescence,
	})
	if !out.SafeToReleaseTurn {
		s.retain = true
	}
	if !out.SafeToReleaseTurn || !out.Resolved {
		return workflowNativeResult{}, errors.Join(runErr, fmt.Errorf("Rexy shell closure is unproved"))
	}
	tool := &providerexecution.RequestTool{
		ID:        call.callID(),
		MessageID: call.messageID(),
		Name:      "shell",
		Status:    "completed",
		Input:     input,
	}
	if runErr != nil {
		tool.Status = "error"
		return workflowNativeResult{tool: tool}, runErr
	}
	text := fmt.Sprintf("Exit code: %d\n%s\n%s", out.Exit, out.Notice, out.Output)
	return workflowNativeResult{text: text, truncated: out.Truncated, tool: tool}, nil
}

func (s *workflowShellRequest) release(ctx context.Context) error {
	if s.scratch == "" || s.retain {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return processguardian.ReleaseShellScratch(cleanup, s.runtimeRoot, s.owner)
}
