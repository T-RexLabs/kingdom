package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"kingdom/internal/core/retryengine"
	"kingdom/internal/core/workflow"
)

// attemptChangedSomething reports whether an attempt wrote a file or ran a
// command in the run's own folder. Kingdom records every tool grant before the
// tool runs, so the answer holds even for an attempt whose process died. A
// grant whose tool cannot change the workspace changed nothing, and neither
// did a grant aborted before its tool started. An attempt that works in a
// private copy, as reviewers and validators do, changed nothing that lasts,
// because the copy is discarded. Doing an attempt again repeats nothing only
// when this is false.
func attemptChangedSomething(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, attemptID string) (bool, error) {
	attemptID = strings.TrimSpace(attemptID)
	var nodeID, nodeClass string
	err := q.QueryRowContext(ctx, `SELECT nr.node_id, COALESCE(wn.node_class, '') FROM attempt_executions ae
		JOIN node_runs nr ON nr.node_run_id = ae.node_run_id
		JOIN workflow_runs wr ON wr.run_id = nr.run_id
		LEFT JOIN workflow_nodes wn ON wn.workflow_definition_id = wr.workflow_definition_id AND wn.node_id = nr.node_id
		WHERE ae.attempt_id = ?`, attemptID).Scan(&nodeID, &nodeClass)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// An attempt Kingdom never recorded has no grants or commands either.
		return false, nil
	case err != nil:
		return false, fmt.Errorf("find attempt %q node: %w", attemptID, err)
	case !workflow.WorksInRunFolder(nodeID, nodeClass):
		return false, nil
	}
	var changed bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM provider_invocations pi JOIN provider_requests pr ON pr.run_invocation_id = pi.provider_invocation_id
		WHERE pi.attempt_id = ? AND (
		  EXISTS(SELECT 1 FROM provider_tool_grants g WHERE g.binding_id = pr.binding_id AND g.changes_workspace = 1 AND g.outcome IS NOT 'aborted')
		  OR EXISTS(SELECT 1 FROM provider_command_calls c WHERE c.binding_id = pr.binding_id AND c.aborted_at IS NULL)))`, attemptID).Scan(&changed)
	if err != nil {
		return false, fmt.Errorf("check attempt %q effects: %w", attemptID, err)
	}
	return changed, nil
}

// errStaleAttemptChanged reports that an unresponsive attempt changed something
// before its provider admission was closed, so it must not be retried.
var errStaleAttemptChanged = errors.New("stale attempt changed something before admission closed")

// AttemptChangedSomething reports whether an attempt wrote a file or ran a
// command in the run's own folder.
func (s *TransitionService) AttemptChangedSomething(ctx context.Context, attemptID string) (bool, error) {
	return attemptChangedSomething(ctx, s.db, attemptID)
}

// DecideWorkOrderRetry turns the retry policy's plan for a failed work-order
// attempt into a decision. An attempt that changed something is never retried
// automatically, because doing it again could repeat that change.
func DecideWorkOrderRetry(plan retryengine.PlanResult, retriesAttempted int, changedSomething bool) (RetryDecisionKind, int, string) {
	kind := RetryDecisionFailFast
	switch {
	case changedSomething:
	case plan.ShouldRetry:
		kind = RetryDecisionRetry
	case plan.DeadLetter:
		kind = RetryDecisionExhausted
	}
	retryIndex := retriesAttempted
	if kind == RetryDecisionRetry {
		retryIndex++
	}
	return kind, min(retryIndex, plan.MaxRetries), workOrderRetryText(kind, changedSomething)
}

func workOrderRetryText(kind RetryDecisionKind, changedSomething bool) string {
	switch {
	case changedSomething:
		return "The step had already changed files or run a command, so Kingdom didn't retry it on its own."
	case kind == RetryDecisionRetry:
		return "The provider failure is eligible for one delayed automatic retry."
	case kind == RetryDecisionExhausted:
		return "The provider retry limit is exhausted and has been escalated."
	default:
		return "The provider failure is classified fail-fast and will not retry automatically."
	}
}
