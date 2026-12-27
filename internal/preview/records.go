package preview

import (
	"context"
	"database/sql"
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

func registerInstance(ctx context.Context, db *sql.DB, record instance, now time.Time) error {
	_, err := db.ExecContext(ctx, `INSERT INTO preview_service_instances(instance_id,run_id,guard_id,ownership_json,state_dir,started_at) VALUES(?,?,?,?,?,?)`,
		record.id, record.runID, record.guardID, record.ownershipJSON, record.stateDir, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("record the preview server: %w", err)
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
