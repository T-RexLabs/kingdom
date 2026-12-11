package orchestration

// Synchronous drivers for tests. Production admission always uses the bounded
// maintenance schedulers; these helpers only call the shared single-record
// executors and keep no scan position of their own.
import (
	"context"
	"strings"
	"testing"
	"time"

	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/testutil"
)

func (o *orchestrationLoop) lockRunWorkspace(runID string) func() {
	if o == nil || strings.TrimSpace(runID) == "" {
		return func() {}
	}
	lock := o.runWorkspaceLock(runID)
	lock.Lock()
	return lock.Unlock
}

func (o *orchestrationLoop) waitForMaintenance(ctx context.Context) error {
	for {
		o.execMu.Lock()
		if len(o.maintenance.active) == 0 {
			o.execMu.Unlock()
			return nil
		}
		changed := o.maintenance.changed
		o.execMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// drainExecutionOutbox projects one page of pending outbox records in order
// and returns how many were published.
func (o *orchestrationLoop) drainExecutionOutbox(ctx context.Context) (int, error) {
	if o == nil || o.executionStore == nil {
		return 0, nil
	}
	pending, err := o.executionStore.ListPendingOutbox(ctx, executionOutboxPassLimit)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, rec := range pending {
		published, err := o.projectExecutionOutboxRecord(ctx, rec)
		if err != nil {
			return processed, err
		}
		if published {
			processed++
		}
	}
	return processed, nil
}

// runMaintenanceScan runs one production admission scan and waits for the
// workers it admitted, returning how many it admitted.
func runMaintenanceScan(t *testing.T, loop *orchestrationLoop, scan func(context.Context) (int, error)) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	admitted, err := scan(ctx)
	if err != nil {
		t.Fatalf("maintenance scan: %v", err)
	}
	if err := loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	return admitted
}

// drainAttemptCancelOutbox runs one page of pending cancellations, from the
// oldest row, through the shared stop and completion executors in one
// synchronous step. It keeps no scan position; paging is the scheduler's job.
func (o *orchestrationLoop) drainAttemptCancelOutbox(ctx context.Context) (int, error) {
	if o == nil || o.executionStore == nil {
		return 0, nil
	}
	ctx = firstNonNilContext(ctx)
	end, err := o.executionStore.PendingAttemptCancelHighWatermark(ctx)
	if err != nil || end.CancelOutboxID == "" {
		return 0, err
	}
	pending, err := o.executionStore.ListPendingAttemptCancels(ctx, executionstore.AttemptCancelCursor{}, end, attemptCancelPassLimit)
	if err != nil {
		return 0, err
	}
	publishedAt := o.now().UTC().Format(time.RFC3339)
	processed := 0
	for _, rec := range pending {
		if err := ctx.Err(); err != nil {
			return processed, err
		}
		ready, err := o.requestAttemptCancelStop(ctx, &rec, publishedAt)
		if err != nil {
			return processed, err
		}
		if !ready {
			continue
		}
		completed, err := o.completeAttemptCancelHandoff(ctx, rec, publishedAt)
		if err != nil {
			return processed, err
		}
		if completed {
			processed++
		}
	}
	return processed, nil
}

func (r *Runtime) drainExecutionOutboxUntilIdle(ctx context.Context) error {
	if r == nil || r.orchestrator == nil {
		return nil
	}
	// Loopless fixtures must admit the same finalization phase that the
	// completion loop normally drives before an outbox record can exist.
	if _, err := r.orchestrator.scheduleProviderTerminalFinalization(ctx); err != nil {
		return err
	}
	if err := r.orchestrator.waitForMaintenance(ctx); err != nil {
		return err
	}
	for {
		processed, err := r.orchestrator.drainExecutionOutbox(ctx)
		if err != nil {
			return err
		}
		if processed == 0 {
			return nil
		}
	}
}

func (r *Runtime) drainExecutionOutboxUntilDrained(ctx context.Context) error {
	if r == nil || r.orchestrator == nil {
		return nil
	}
	for {
		processed, err := r.orchestrator.drainExecutionOutbox(ctx)
		if err != nil {
			return err
		}
		pending, err := r.hasPendingExecutionOutbox(ctx)
		if err != nil {
			return err
		}
		if !pending {
			return nil
		}
		if processed > 0 {
			continue
		}
		if err := sleepWithContext(ctx, nil, r.completionProjectionInterval()); err != nil {
			return err
		}
	}
}
