package orchestration

import (
	"context"
	"errors"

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
// by Kingdom's own stop.
func interruptedByRuntimeStop(executionCtx context.Context, outcome opencode.ExecutionOutcome) bool {
	return outcome.State == "cancelled" && errors.Is(context.Cause(executionCtx), errRuntimeStopping)
}
