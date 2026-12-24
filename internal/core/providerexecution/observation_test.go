package providerexecution

import (
	"errors"
	"fmt"
	"testing"
)

// TestCanonicalProviderErrorCodeClassifiesOpenCodeErrorTypes pins every
// Session.StructuredError type OpenCode 2.5.1 through 2.6.7 reports for a failed
// execution.
func TestCanonicalProviderErrorCodeClassifiesOpenCodeErrorTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		code   string
		status int
		want   string
	}{
		{code: "provider.content-filter", status: 400, want: "llm_content_filtered"},
		{code: "provider.auth", status: 401, want: "llm_authentication_failed"},
		{code: "provider.go-access", status: 403, want: "llm_usage_limit_reached"},
		{code: "provider.quota", status: 429, want: "llm_usage_limit_reached"},
		{code: "provider.chatgpt-limit", status: 429, want: "llm_usage_limit_reached"},
		{code: "provider.chatgpt-workspace-limit", status: 429, want: "llm_usage_limit_reached"},
		{code: "provider.free-limit", status: 429, want: "llm_usage_limit_reached"},
		{code: "provider.budget-limit", status: 402, want: "llm_usage_limit_reached"},
		{code: "provider.model-budget-limit", status: 402, want: "llm_usage_limit_reached"},
		{code: "provider.go-limit", status: 429, want: "llm_usage_limit_reached"},
		{code: "provider.go-active", status: 429, want: "llm_usage_limit_reached"},
		{code: "provider.rate-limit", status: 429, want: "llm_rate_limited"},
		{code: "provider.no-route", want: "llm_model_unavailable"},
		{code: "provider.invalid-output", want: "llm_invalid_response"},
		{code: "provider.transport", want: "transient_transport"},
		{code: "provider.timeout", want: "transient_transport"},
		{code: "provider.internal", want: "transient_transport"},
		{code: "provider.invalid-request", status: 400, want: "provider_unknown_failure"},
		{code: "provider.unsupported-operation", want: "provider_unknown_failure"},
		{code: "provider.unknown", want: "provider_unknown_failure"},
		{code: "output-limit", want: "provider_unknown_failure"},
		{code: "unknown", status: 429, want: "llm_rate_limited"},
		{code: "unknown", status: 408, want: "transient_transport"},
		{code: "unknown", status: 503, want: "transient_transport"},
		{code: "unknown", status: 400, want: "provider_unknown_failure"},
		{code: "", want: "provider_unknown_failure"},
		{code: "quota_exceeded", status: 400, want: "provider_unknown_failure"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%d", tt.code, tt.status), func(t *testing.T) {
			if got := string(CanonicalProviderErrorCode(tt.code, tt.status)); got != tt.want {
				t.Fatalf("canonical provider error code=%q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateServerResponseSuccess(t *testing.T) {
	t.Parallel()
	valid := successfulRequestObservation()
	if err := ValidateServerResponseSuccess(valid); err != nil {
		t.Fatalf("valid observation rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*InvocationStreamObservation)
		reason string
	}{
		{name: "finish reason", mutate: func(o *InvocationStreamObservation) { o.NormalizedFinishReason = "length" }, reason: "provider_incomplete_turn"},
		{name: "missing final turn", mutate: func(o *InvocationStreamObservation) { o.FinalTurnID = "" }, reason: "provider_unknown_failure"},
		{name: "missing request", mutate: func(o *InvocationStreamObservation) { o.Request = nil }, reason: "provider_incomplete_turn"},
		{name: "empty output", mutate: func(o *InvocationStreamObservation) { o.CanonicalTerminalText = " " }, reason: "provider_empty_output"},
		{name: "pending tools", mutate: func(o *InvocationStreamObservation) { o.PendingToolCount = 1 }, reason: "provider_incomplete_turn"},
		{name: "nonterminal tool", mutate: func(o *InvocationStreamObservation) { o.ToolCalls[0].Status = "running" }, reason: "provider_incomplete_turn"},
		{name: "later event", mutate: func(o *InvocationStreamObservation) { o.LaterEventAfterTerminal = true }, reason: "provider_incomplete_turn"},
		{name: "timeout", mutate: func(o *InvocationStreamObservation) { o.TimedOut = true }, reason: "timeout"},
		{name: "cancelled", mutate: func(o *InvocationStreamObservation) { o.Cancelled = true }, reason: "provider_cancelled"},
		{name: "unstructured provider error", mutate: func(o *InvocationStreamObservation) { o.ProviderError = "upstream failed" }, reason: "provider_unknown_failure"},
		{name: "unstructured quota prose", mutate: func(o *InvocationStreamObservation) { o.ProviderError = "quota exceeded" }, reason: "provider_unknown_failure"},
		{name: "rate limited provider error", mutate: func(o *InvocationStreamObservation) { o.ProviderErrorPresent = true; o.ProviderErrorStatus = 429 }, reason: "llm_rate_limited"},
		{name: "content filtered provider error", mutate: func(o *InvocationStreamObservation) {
			o.ProviderErrorPresent = true
			o.ProviderErrorCode = "provider.content-filter"
		}, reason: "llm_content_filtered"},
		{name: "malformed", mutate: func(o *InvocationStreamObservation) { o.MalformedProtocolCount = 1 }, reason: "provider_unknown_failure"},
		{name: "conflict", mutate: func(o *InvocationStreamObservation) { o.ConflictingTerminalEvidence = true }, reason: "provider_incomplete_turn"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			observation := valid
			observation.ToolCalls = append([]InvocationToolObservation(nil), valid.ToolCalls...)
			tt.mutate(&observation)
			err := ValidateServerResponseSuccess(observation)
			var invalid *InvalidServerResponseObservationError
			if !errors.As(err, &invalid) || invalid.ReasonCode != tt.reason {
				t.Fatalf("expected %q, got %v", tt.reason, err)
			}
		})
	}
}
