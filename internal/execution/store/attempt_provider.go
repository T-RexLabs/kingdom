package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ActiveAttemptProviderInstance returns the durable request owner. An attempt
// with no active binding has no provider that can be identified this way.
func (s *Store) ActiveAttemptProviderInstance(ctx context.Context, attemptID string) (string, error) {
	var instanceID string
	err := s.db.QueryRowContext(ctx, `SELECT pr.instance_id
		FROM attempt_executions ae
		JOIN provider_requests pr ON pr.run_invocation_id = ae.active_provider_invocation_id
		WHERE ae.attempt_id = ?`, attemptID).Scan(&instanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load active provider for attempt %q: %w", attemptID, err)
	}
	return instanceID, nil
}
