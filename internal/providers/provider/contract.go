// Package provider defines the request lifecycle shared by Kingdom's backends.
package provider

import (
	"context"
	"fmt"
	"io"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/processguardian"
)

// Provider prepares an identity without dispatching work. The caller must bind
// that identity to its canonical invocation before calling Execute.
type Provider interface {
	Prepare(context.Context, ExecuteRequest) (Prepared, error)
	Execute(context.Context, ExecuteRequest) (ExecuteResponse, error)
	Cancel(ctx context.Context, attemptID string) error
	Discard(ctx context.Context, invocationID string) error
}

type Prepared struct {
	ProviderSessionID string
	Identity          providerexecution.RequestIdentity
}

type ExecuteRequest struct {
	AttemptID    string
	InvocationID string
	// RunID names the run whose home shell commands share. OpenCode requires
	// it for requests whose agent has access to the shell.
	RunID                   string
	ProviderSessionID       string
	ForceNewSession         bool
	ResumeFrom              *SessionResume
	Model                   string
	Variant                 string
	Agent                   string
	WorkspacePath           string
	System                  string
	KeepSession             bool
	FirstEventTimeout       time.Duration
	StreamInactivityTimeout time.Duration

	// WorkspaceAccess is supplied by the host after preparing a workspace for
	// this invocation. Native tool backends must not infer it from the prompt.
	WorkspaceAccess *WorkspaceAccess

	// Each execution opens and closes its prompt once. The continuation prompt
	// contains only the input not already in the reused session's history.
	OpenPrompt             func(context.Context) (io.ReadCloser, error)
	OpenContinuationPrompt func(context.Context) (io.ReadCloser, error)

	OnProgress func(text string)
	// OnInvocationStarted means the backend has durably accepted the request.
	OnInvocationStarted func()

	// Both guardian callbacks are required to admit commands. Ownership must
	// be persisted before release, and quiescence after the command tree stops
	// and its streams drain. Do not expose the capability in diagnostics.
	OnCommandGuardianOwnership  func(context.Context, CommandGuardianOwnership) error
	OnCommandGuardianQuiescence func(context.Context, CommandGuardianQuiescence) error

	// Activity must be provider-emitted. Its content sources remain valid only
	// for the duration of this synchronous callback.
	OnActivity func(ExecuteActivityObservation)
}

type CommandGuardianOwnership struct {
	CommandOrdinal int
	StartedAt      string
	AcknowledgedAt string
	Ownership      processguardian.Ownership
}

type CommandGuardianQuiescence struct {
	CommandOrdinal int
	ExitedAt       string
	QuiescentAt    string
	Result         processguardian.Result
}

const AttemptEventTypeProgress = "attempt.progress"

const (
	ExecuteActivityKindMessage   = "message"
	ExecuteActivityKindTool      = "tool"
	ExecuteActivityKindReasoning = "reasoning"
	ExecuteActivityKindProgress  = "progress"
)

type ExecuteActivityObservation = providerexecution.ActivityObservation
type TokenUsage = providerexecution.TokenUsage
type InvocationStreamObservation = providerexecution.InvocationStreamObservation
type InvocationToolObservation = providerexecution.InvocationToolObservation

// ExecutionOutcome is the canonical terminal outcome. Callers must persist it
// without inferring reason codes from error text.
type ExecutionOutcome struct {
	State          string `json:"state,omitempty"`
	ReasonCode     string `json:"reason_code,omitempty"`
	FailureText    string `json:"failure_text,omitempty"`
	EvidenceSource string `json:"evidence_source,omitempty"`
}

type ExecuteResponse struct {
	OutputText string `json:"output_text,omitempty"`
	// Referenced answers are opened with providerexecution.OpenTerminalText.
	// OutputPreview is bounded display data, never terminal authority.
	OutputPreview        string                      `json:"output_preview,omitempty"`
	Tokens               TokenUsage                  `json:"tokens"`
	ProviderSessionID    string                      `json:"provider_session_id,omitempty"`
	ProviderInvocationID string                      `json:"provider_invocation_id,omitempty"`
	ProviderInvocationAt string                      `json:"provider_invocation_at,omitempty"`
	Outcome              ExecutionOutcome            `json:"outcome,omitempty"`
	StreamObservation    InvocationStreamObservation `json:"stream_observation"`
}

type AttemptNotFoundError struct {
	AttemptID string
}

func (e *AttemptNotFoundError) Error() string {
	return fmt.Sprintf("attempt not found: %q", e.AttemptID)
}

// SessionCheckpoint records conversation continuity, not request success.
type SessionCheckpoint struct {
	MessageID      string `json:"message_id"`
	MessagesSHA256 string `json:"messages_sha256"`
}

// SessionCheckpointer captures provider context after old ownership is closed.
// The caller reserves the workspace until it has captured the matching files.
type SessionCheckpointer interface {
	CaptureSessionCheckpoint(context.Context, providerexecution.RequestIdentity) (SessionCheckpoint, error)
}

// SessionResume requests exact adoption of a closed predecessor's checkpoint.
// The backend must not fall back to a new session if adoption fails.
type SessionResume struct {
	Source     providerexecution.RequestIdentity
	Checkpoint SessionCheckpoint
}
