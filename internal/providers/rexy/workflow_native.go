package rexy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
)

type workflowNativeAuthority interface {
	AdmitNative(context.Context, providerrequest.NativeCall) (providerrequest.Grant, error)
	FinishNative(context.Context, providerexecution.RequestIdentity, providerrequest.NativeReceipt) error
}

type workflowNativeResult struct {
	text      string
	truncated bool
	tool      *providerexecution.RequestTool
}

// runAdmittedNative runs an already validated, synchronous local file operation
// behind the durable request grant. Shell calls require the separate command
// claim and guardian protocol and must never go through this path.
func runAdmittedNative(
	ctx context.Context,
	authority workflowNativeAuthority,
	identity providerexecution.RequestIdentity,
	call workflowCall,
	operation func(context.Context) (string, bool, error),
) (workflowNativeResult, error) {
	if err := ctx.Err(); err != nil {
		return workflowNativeResult{}, err
	}
	input, err := providerexecution.ToolInputDigests(call.Proposal.Arguments)
	if err != nil {
		return workflowNativeResult{}, err
	}
	grant, err := authority.AdmitNative(ctx, providerrequest.NativeCall{
		Identity:  identity,
		MessageID: call.messageID(),
		CallID:    call.callID(),
		Tool:      call.Proposal.Name,
		Input:     call.Proposal.Arguments,
	})
	if err != nil {
		return workflowNativeResult{}, err
	}
	if !grant.Execute {
		return workflowNativeResult{}, fmt.Errorf("Rexy native tool grant is a replay; no result was recovered")
	}

	var text string
	var truncated bool
	outcome := "aborted"
	runErr := ctx.Err()
	started := runErr == nil
	if started {
		text, truncated, runErr = operation(ctx)
		outcome = "completed"
		if runErr != nil {
			outcome = "failed"
		}
	}

	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err = authority.FinishNative(settle, identity, providerrequest.NativeReceipt{
		GrantID: grant.ID,
		Digest:  grant.Digest,
		Outcome: outcome,
		Started: &started,
	})
	if err != nil {
		return workflowNativeResult{}, errors.Join(err, runErr)
	}
	tool := providerexecution.RequestTool{
		ID:        call.callID(),
		MessageID: call.messageID(),
		Name:      call.Proposal.Name,
		Status:    "completed",
		Input:     input,
	}
	if runErr != nil {
		tool.Status = "error"
		return workflowNativeResult{tool: &tool}, runErr
	}
	return workflowNativeResult{text: text, truncated: truncated, tool: &tool}, nil
}
