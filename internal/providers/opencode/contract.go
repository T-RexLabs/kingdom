package opencode

import "kingdom/internal/providers/provider"

// These aliases let the adapter and its fixture share the runtime's contract.
type (
	Model                       = provider.Model
	ModelVariant                = provider.ModelVariant
	Provider                    = provider.Provider
	Prepared                    = provider.Prepared
	ExecuteRequest              = provider.ExecuteRequest
	ExecuteResponse             = provider.ExecuteResponse
	CommandGuardianOwnership    = provider.CommandGuardianOwnership
	CommandGuardianQuiescence   = provider.CommandGuardianQuiescence
	ExecuteActivityObservation  = provider.ExecuteActivityObservation
	TokenUsage                  = provider.TokenUsage
	InvocationStreamObservation = provider.InvocationStreamObservation
	InvocationToolObservation   = provider.InvocationToolObservation
	ExecutionOutcome            = provider.ExecutionOutcome
	AttemptNotFoundError        = provider.AttemptNotFoundError
	SessionCheckpoint           = provider.SessionCheckpoint
	SessionCheckpointer         = provider.SessionCheckpointer
	SessionResume               = provider.SessionResume
)

const (
	AttemptEventTypeProgress     = provider.AttemptEventTypeProgress
	ExecuteActivityKindMessage   = provider.ExecuteActivityKindMessage
	ExecuteActivityKindTool      = provider.ExecuteActivityKindTool
	ExecuteActivityKindReasoning = provider.ExecuteActivityKindReasoning
	ExecuteActivityKindProgress  = provider.ExecuteActivityKindProgress
)
