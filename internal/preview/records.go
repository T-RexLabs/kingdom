package preview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// instance is a preview server Kingdom started, as recorded before the
// guardian released it.
type instance struct {
	id            string
	runID         string
	guardID       string
	ownershipJSON string
	// stateDir holds the server's home and scratch; it goes once the server
	// is proven stopped.
	stateDir string
}

// closure says how an instance was proven to have stopped.
type closure string

const (
	closedByGuardian closure = "guardian"
	closedByAbsence  closure = "absence"
)

// errFolderUnavailable means the run's folder is being removed or replaced.
var errFolderUnavailable = errors.New("the run's folder is being removed or replaced")

// folderInUse holds while a run's folder may not be used: its worktree is
// claimed for cleanup or cleaned, or its folder is quarantined for
// replacement. Both removals check that the run's previews are closed only
// after they set that state, so a preview recorded while it does not hold
// keeps the folder, and none is recorded once it holds.
const folderInUse = `EXISTS(SELECT 1 FROM run_worktrees WHERE run_id = ? AND (cleanup_owner <> '' OR state = 'cleaned'))
	OR EXISTS(SELECT 1 FROM run_execution_targets WHERE run_id = ? AND state = 'unknown')`

func folderAvailable(ctx context.Context, db *sql.DB, runID string) error {
	var unavailable bool
	if err := db.QueryRowContext(ctx, `SELECT `+folderInUse, runID, runID).Scan(&unavailable); err != nil {
		return fmt.Errorf("check the run's folder: %w", err)
	}
	if unavailable {
		return errFolderUnavailable
	}
	return nil
}

// registerInstance records a server before its guardian releases it, unless
// the run's folder is being removed or replaced.
func registerInstance(ctx context.Context, db *sql.DB, record instance, now time.Time) error {
	result, err := db.ExecContext(ctx, `INSERT INTO preview_service_instances(instance_id,run_id,guard_id,ownership_json,state_dir,started_at)
		SELECT ?,?,?,?,?,? WHERE NOT (`+folderInUse+`)`,
		record.id, record.runID, record.guardID, record.ownershipJSON, record.stateDir, now.UTC().Format(time.RFC3339Nano), record.runID, record.runID)
	if err != nil {
		return fmt.Errorf("record the preview server: %w", err)
	}
	if inserted, err := result.RowsAffected(); err != nil || inserted != 1 {
		return errors.Join(errFolderUnavailable, err)
	}
	return nil
}

// closeInstance records that an instance stopped. The first proof stays.
func closeInstance(ctx context.Context, db *sql.DB, id string, basis closure, now time.Time) error {
	_, err := db.ExecContext(ctx, `UPDATE preview_service_instances SET quiescent_at=?,quiescence_basis=? WHERE instance_id=? AND quiescent_at IS NULL`,
		now.UTC().Format(time.RFC3339Nano), string(basis), id)
	if err != nil {
		return fmt.Errorf("record that the preview server stopped: %w", err)
	}
	return nil
}

func openInstanceIDs(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	records, err := openInstances(ctx, db)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(records))
	for _, record := range records {
		ids[record.id] = true
	}
	return ids, nil
}

func openInstances(ctx context.Context, db *sql.DB) ([]instance, error) {
	rows, err := db.QueryContext(ctx, `SELECT instance_id,run_id,guard_id,ownership_json,state_dir FROM preview_service_instances WHERE quiescent_at IS NULL ORDER BY instance_id`)
	if err != nil {
		return nil, fmt.Errorf("list open preview servers: %w", err)
	}
	defer rows.Close()
	var instances []instance
	for rows.Next() {
		var record instance
		if err := rows.Scan(&record.id, &record.runID, &record.guardID, &record.ownershipJSON, &record.stateDir); err != nil {
			return nil, err
		}
		instances = append(instances, record)
	}
	return instances, rows.Err()
}
