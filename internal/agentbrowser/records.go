package agentbrowser

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// instance is a browser Kingdom started, as recorded before the guardian
// released it.
type instance struct {
	id            string
	scope         Scope
	guardID       string
	ownershipJSON string
	// stateDir holds the browser's profile, home and scratch; it goes once
	// the browser is proven stopped.
	stateDir string
}

// closure says how an instance was proven to have stopped.
type closure string

const (
	closedByGuardian closure = "guardian"
	closedByAbsence  closure = "absence"
)

func registerInstance(ctx context.Context, db *sql.DB, record instance, now time.Time) error {
	if _, err := db.ExecContext(ctx, `INSERT INTO browser_instances(instance_id,run_id,planning_session_id,guard_id,ownership_json,state_dir,started_at) VALUES (?,?,?,?,?,?,?)`,
		record.id, nullable(record.scope.RunID), nullable(record.scope.PlanningSessionID), record.guardID, record.ownershipJSON, record.stateDir, now.UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("record the browser: %w", err)
	}
	return nil
}

// closeInstance records that an instance stopped. The first proof stays.
func closeInstance(ctx context.Context, db *sql.DB, id string, basis closure, now time.Time) error {
	_, err := db.ExecContext(ctx, `UPDATE browser_instances SET quiescent_at=?,quiescence_basis=? WHERE instance_id=? AND quiescent_at IS NULL`,
		now.UTC().Format(time.RFC3339Nano), string(basis), id)
	if err != nil {
		return fmt.Errorf("record that the browser stopped: %w", err)
	}
	return nil
}

func openInstances(ctx context.Context, db *sql.DB) ([]instance, error) {
	rows, err := db.QueryContext(ctx, `SELECT instance_id,COALESCE(run_id,''),COALESCE(planning_session_id,''),guard_id,ownership_json,state_dir FROM browser_instances WHERE quiescent_at IS NULL ORDER BY instance_id`)
	if err != nil {
		return nil, fmt.Errorf("list open browsers: %w", err)
	}
	defer rows.Close()
	var instances []instance
	for rows.Next() {
		var record instance
		if err := rows.Scan(&record.id, &record.scope.RunID, &record.scope.PlanningSessionID, &record.guardID, &record.ownershipJSON, &record.stateDir); err != nil {
			return nil, err
		}
		instances = append(instances, record)
	}
	return instances, rows.Err()
}

// nullable stores an empty scope field as NULL.
func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}
