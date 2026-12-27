package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AttemptBackend returns the run owner and, when bound, the request instance.
// The instance distinguishes the advisor pilot from the owning workflow.
func (s *Store) AttemptBackend(ctx context.Context, attemptID string) (engine, instanceID string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT wr.backend_engine, COALESCE(pr.instance_id, '')
		FROM attempt_executions ae
		JOIN workflow_runs wr ON wr.run_id = ae.run_id
		LEFT JOIN provider_requests pr ON pr.run_invocation_id = ae.active_provider_invocation_id
		WHERE ae.attempt_id = ?`, attemptID).Scan(&engine, &instanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("load workflow backend for attempt %q: %w", attemptID, err)
	}
	return engine, instanceID, nil
}
