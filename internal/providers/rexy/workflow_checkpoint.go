package rexy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
)

const workflowTranscriptVersion = 1

type workflowTranscript struct {
	Source     string            `json:"managed_source,omitempty"`
	Checkpoint string            `json:"managed_checkpoint,omitempty"`
	Version    int               `json:"version"`
	Model      string            `json:"model"`
	System     string            `json:"system"`
	Tools      []workflowTool    `json:"tools"`
	Messages   []workflowMessage `json:"messages"`
	Remaining  int               `json:"remaining_calls"`
}

type durableWorkflowJournal struct {
	authority *providerrequest.Authority
	identity  providerexecution.RequestIdentity
	turn      workflowTurn
}

func (j durableWorkflowJournal) begin(ctx context.Context, index int) error {
	return j.authority.BeginRexyTurn(ctx, j.identity, index)
}

func (j durableWorkflowJournal) complete(ctx context.Context, index int, cursor workflowCursor) error {
	transcript := workflowTranscript{
		Version: workflowTranscriptVersion, Source: cursor.source, Checkpoint: cursor.checkpoint, Model: j.turn.Model, System: j.turn.System,
		Tools: j.turn.Tools, Messages: cursor.history.messages, Remaining: cursor.remaining,
	}
	data, err := json.Marshal(transcript)
	if err != nil {
		return err
	}
	return j.authority.CompleteRexyTurn(ctx, j.identity, index, data)
}

var _ provider.SessionCheckpointer = (*WorkflowExecutor)(nil)

func (e *WorkflowExecutor) CaptureSessionCheckpoint(ctx context.Context, identity providerexecution.RequestIdentity) (provider.SessionCheckpoint, error) {
	index, data, err := e.authority.LoadRexyBoundary(ctx, identity, nil)
	if err != nil {
		return provider.SessionCheckpoint{}, fmt.Errorf("load completed Rexy turn: %w", err)
	}
	return workflowCheckpoint(index, data), nil
}

func workflowCheckpoint(index int, data []byte) provider.SessionCheckpoint {
	digest := sha256.Sum256(data)
	return provider.SessionCheckpoint{MessageID: fmt.Sprintf("completed-turn-%d", index), MessagesSHA256: hex.EncodeToString(digest[:])}
}

func (e *WorkflowExecutor) workflowCursor(ctx context.Context, req provider.ExecuteRequest, identity providerexecution.RequestIdentity, input rexyTurn, turn workflowTurn) (workflowCursor, error) {
	if req.ResumeFrom == nil {
		return freshWorkflowCursor(input.Prompt), nil
	}
	resume := req.ResumeFrom
	index, data, err := e.authority.LoadRexyBoundary(ctx, resume.Source, &identity)
	if err != nil {
		return workflowCursor{}, fmt.Errorf("load Rexy resume transcript: %w", err)
	}
	if workflowCheckpoint(index, data) != resume.Checkpoint {
		return workflowCursor{}, fmt.Errorf("Rexy resume transcript does not match the checkpoint")
	}
	var saved workflowTranscript
	if err := json.Unmarshal(data, &saved); err != nil {
		return workflowCursor{}, fmt.Errorf("decode Rexy resume transcript: %w", err)
	}
	if saved.Version != workflowTranscriptVersion || saved.Model != turn.Model || saved.System != turn.System || !reflect.DeepEqual(saved.Tools, turn.Tools) {
		return workflowCursor{}, fmt.Errorf("Rexy resume requires the original model and tool configuration")
	}
	if (e.managed != nil) != (saved.Source != "" && saved.Checkpoint != "") {
		return workflowCursor{}, fmt.Errorf("Rexy resume transport changed")
	}
	if index < 1 || index >= workflowMaxTurns || saved.Remaining < 0 || saved.Remaining >= workflowMaxCalls || len(saved.Messages) == 0 {
		return workflowCursor{}, fmt.Errorf("Rexy resume transcript has no valid continuation")
	}
	// Prior tool calls remain model context only. Only newly proposed calls can
	// enter this request's authority, which is bound to the new invocation.
	messages := append(saved.Messages, workflowMessage{Sequence: int64(len(saved.Messages) + 1), Kind: "request", Text: input.Prompt})
	return workflowCursor{source: saved.Source, checkpoint: saved.Checkpoint, history: workflowHistory{messages: messages}, nextTurn: index + 1, remaining: saved.Remaining}, nil
}
