package orchestration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"kingdom/internal/processguardian"
)

// releaseEndedRunHomes ends the holds of runs that are over on their shared
// shell homes, so each run's package caches go with it. One sweep covers every
// way a run ends, including while Kingdom was stopped.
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
		if err := processguardian.ReleaseRunHome(ctx, o.guardianRuntimeRoot, runID); err != nil {
			return fmt.Errorf("release run home: %w", err)
		}
	}
	return nil
}
