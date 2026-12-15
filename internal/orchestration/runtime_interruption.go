package orchestration

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"kingdom/internal/providers/opencode"
	"kingdom/internal/state"
)

// errRuntimeStopping is the cancellation cause of work that Kingdom's own stop
// interrupts, as opposed to an operator's cancellation or a lost lease.
var errRuntimeStopping = errors.New("kingdom is stopping")

// runtimeStopContext derives the context of the work the runtime dispatches.
// Stopping the runtime, through the returned cancel or through ctx, cancels it
// with errRuntimeStopping.
func runtimeStopContext(ctx context.Context) (context.Context, context.CancelFunc) {
	stopCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stopWatching := context.AfterFunc(ctx, func() { cancel(errRuntimeStopping) })
	return stopCtx, func() {
		stopWatching()
		cancel(errRuntimeStopping)
	}
}

// runtimeInterruptedOutcome is the outcome of an attempt whose Kingdom process
// stopped while it ran. Completion continues the step when it can.
func runtimeInterruptedOutcome() opencode.ExecutionOutcome {
	return opencode.ExecutionOutcome{State: "failed", ReasonCode: state.ReasonCodeRuntimeInterrupted, FailureText: state.RuntimeInterruptedFailureText, EvidenceSource: "request"}
}

// interruptedByRuntimeStop reports whether a cancelled attempt was cancelled
// by Kingdom's own stop. An operator's pending cancellation keeps its meaning,
// as it does in lost-handoff recovery; when that cannot be read, the attempt
// stays cancelled rather than being continued.
func (o *orchestrationLoop) interruptedByRuntimeStop(executionCtx context.Context, attemptID string, outcome opencode.ExecutionOutcome) bool {
	if outcome.State != "cancelled" || !errors.Is(context.Cause(executionCtx), errRuntimeStopping) {
		return false
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(executionCtx), 5*time.Second)
	defer cancel()
	var cancelPending bool
	if err := o.db.QueryRowContext(readCtx, `SELECT EXISTS(SELECT 1 FROM attempt_cancel_outbox WHERE attempt_id = ? AND status = 'pending')`, attemptID).Scan(&cancelPending); err != nil {
		slog.Warn("could not tell a stop from a cancellation; the attempt stays cancelled", "attempt_id", attemptID, "error", err)
		return false
	}
	return !cancelPending
}
