package orchestration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"kingdom/internal/processguardian"
)

// releaseEndedRunHomes ends the holds of runs that are over on their shared
// shell homes, so each run's package caches go with it. One sweep covers every
// way a run ends, including while Kingdom was stopped. A home can hold
// gigabytes, so it is removed in the background, never on the dispatch path;
// a removal cut short by a stop resumes at the next start.
func (o *orchestrationLoop) releaseEndedRunHomes(ctx context.Context) error {
	if o.guardianRuntimeRoot == "" || o.db == nil {
		return nil
	}
	runs, err := processguardian.RunHomeOwners(o.guardianRuntimeRoot)
	if err != nil {
		return fmt.Errorf("list run homes: %w", err)
	}
	for _, runID := range runs {
		var ended bool
		err := o.db.QueryRowContext(ctx, `SELECT run_status IN ('succeeded', 'failed', 'cancelled') FROM workflow_runs WHERE run_id = ?`, runID).Scan(&ended)
		if errors.Is(err, sql.ErrNoRows) {
			ended = true
		} else if err != nil {
			return fmt.Errorf("load run status for its home: %w", err)
		}
		if !ended {
			continue
		}
		if _, releasing := o.runHomeReleases.LoadOrStore(runID, struct{}{}); releasing {
			continue
		}
		o.runHomeReleaseWork.Add(1)
		go func() {
			defer o.runHomeReleaseWork.Done()
			defer o.runHomeReleases.Delete(runID)
			if err := processguardian.ReleaseRunHome(context.WithoutCancel(ctx), o.guardianRuntimeRoot, runID); err != nil {
				slog.Warn("run home release deferred", "run_id", runID, "error", err)
			}
		}()
	}
	return nil
}
