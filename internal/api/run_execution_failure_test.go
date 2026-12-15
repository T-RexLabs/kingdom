package api

import (
	"database/sql"
	"testing"
)

func TestRunExecutionFailureDoesNotAskTheOperatorToResolveKingdomsOwnStop(t *testing.T) {
	failure := buildRunExecutionFailureFor(sql.NullString{String: "runtime_interrupted", Valid: true}, sql.NullString{String: "Kingdom stopped while this step was running.", Valid: true})
	if failure == nil || failure.Classification != "interrupted" || !failure.Retryable || failure.Category != "runtime" {
		t.Fatalf("failure=%+v", failure)
	}
	unknown := buildRunExecutionFailureFor(sql.NullString{String: "provider_terminal_handoff_lost", Valid: true}, sql.NullString{String: "lost", Valid: true})
	if unknown == nil || unknown.Classification != "non_retryable" || unknown.Retryable {
		t.Fatalf("an unknown failure is no longer non-retryable: %+v", unknown)
	}
}
