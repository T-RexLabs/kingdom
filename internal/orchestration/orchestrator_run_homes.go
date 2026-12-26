package orchestration

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"kingdom/internal/processguardian"
)

// releaseEndedRunHomes ends the holds of runs that are over on their shared
// shell homes, so each run's package caches go with it. One sweep covers every
// way a run ends, including while Kingdom was stopped. A home can hold
// gigabytes, so it is removed in the background, never on the dispatch path;
// a removal cut short by a stop resumes at the next start. The sweep is
// cleanup: what fails is logged and tried again, and never holds up dispatch.
func (o *orchestrationLoop) releaseEndedRunHomes(ctx context.Context) {
	if o.guardianRuntimeRoot == "" || o.db == nil {
		return
	}
	runs, err := processguardian.RunHomeOwners(o.guardianRuntimeRoot)
	if err != nil {
		slog.Warn("run home sweep deferred", "error", err)
		return
	}
	for _, runID := range runs {
		ended, err := o.runEnded(ctx, runID)
		if err != nil {
			slog.Warn("run home sweep deferred", "run_id", runID, "error", err)
			continue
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
			// The run is checked again while none of its requests can take a
			// hold, because a failed run can be reopened in between.
			ended := func(ctx context.Context) (bool, error) { return o.runEnded(ctx, runID) }
			if err := processguardian.ReleaseRunHome(context.WithoutCancel(ctx), o.guardianRuntimeRoot, runID, ended); err != nil {
				slog.Warn("run home release deferred", "run_id", runID, "error", err)
			}
		}()
	}
}

// runEnded reports whether a run is over or no longer exists.
func (o *orchestrationLoop) runEnded(ctx context.Context, runID string) (bool, error) {
	var ended bool
	err := o.db.QueryRowContext(ctx, `SELECT run_status IN ('succeeded', 'failed', 'cancelled') FROM workflow_runs WHERE run_id = ?`, runID).Scan(&ended)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return ended, err
}
