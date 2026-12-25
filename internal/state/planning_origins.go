package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
)

// PlanningSessionOrigin is the run Open Item a planning session follows up.
type PlanningSessionOrigin struct {
	RunID        string
	OpenItemText string
}

// PlanningSessionOriginDetail adds what the planner and the session page say
// about the run.
type PlanningSessionOriginDetail struct {
	PlanningSessionOrigin
	RunTitle    string
	WorkOrderID string
}

func insertPlanningSessionOrigin(ctx context.Context, exec sqlExecutor, planningSessionID string, origin PlanningSessionOrigin) error {
	runID := strings.TrimSpace(origin.RunID)
	if runID == "" || strings.TrimSpace(origin.OpenItemText) == "" {
		return fmt.Errorf("planning session origin needs a run and an Open Item")
	}
	if _, err := exec.ExecContext(ctx,
		`INSERT INTO planning_session_origins (planning_session_id, run_id, open_item_text) VALUES (?, ?, ?)`,
		strings.TrimSpace(planningSessionID), runID, origin.OpenItemText,
	); err != nil {
		return fmt.Errorf("insert planning session origin: %w", err)
	}
	return nil
}

// GetSessionOrigin returns the Open Item the session follows up, if any.
func (s *PlanningStore) GetSessionOrigin(ctx context.Context, planningSessionID string) (PlanningSessionOriginDetail, bool, error) {
	var detail PlanningSessionOriginDetail
	err := s.db.QueryRowContext(ctx,
		`SELECT o.run_id, o.open_item_text, d.work_order_title, wr.work_order_id
		 FROM planning_session_origins o
		 JOIN workflow_runs wr ON wr.run_id = o.run_id
		 JOIN work_orders d ON d.work_order_id = wr.work_order_id
		 WHERE o.planning_session_id = ?`,
		strings.TrimSpace(planningSessionID),
	).Scan(&detail.RunID, &detail.OpenItemText, &detail.RunTitle, &detail.WorkOrderID)
	if errors.Is(err, sql.ErrNoRows) {
		return PlanningSessionOriginDetail{}, false, nil
	}
	if err != nil {
		return PlanningSessionOriginDetail{}, false, fmt.Errorf("get planning session origin: %w", err)
	}
	return detail, true, nil
}

// CopyWorkOrderText streams a Work Order's text, such as the one a session's
// origin run carried out.
func (s *PlanningStore) CopyWorkOrderText(ctx context.Context, workOrderID string, dst io.Writer) error {
	return CopyWorkOrderText(ctx, s.db, workOrderID, dst)
}

// rowsQuerier runs a read query on a database or inside a transaction.
type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// OpenItemPlanningSessions returns, for each run, the latest planning session
// started from each of its Open Items, keyed by the item's text.
func OpenItemPlanningSessions(ctx context.Context, q rowsQuerier, runIDs []string) (map[string]map[string]string, error) {
	result := make(map[string]map[string]string, len(runIDs))
	if len(runIDs) == 0 {
		return result, nil
	}
	args := make([]any, 0, len(runIDs))
	for _, runID := range runIDs {
		args = append(args, runID)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT o.run_id, o.open_item_text, o.planning_session_id
		 FROM planning_session_origins o
		 JOIN planning_sessions s ON s.planning_session_id = o.planning_session_id
		 WHERE o.run_id IN (?`+strings.Repeat(",?", len(runIDs)-1)+`)
		 ORDER BY s.created_at, o.planning_session_id`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("list Open Item planning sessions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var runID, text, sessionID string
		if err := rows.Scan(&runID, &text, &sessionID); err != nil {
			return nil, fmt.Errorf("scan Open Item planning session: %w", err)
		}
		if result[runID] == nil {
			result[runID] = map[string]string{}
		}
		// Rows come oldest first, so the latest session wins.
		result[runID][text] = sessionID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list Open Item planning sessions: %w", err)
	}
	return result, nil
}
