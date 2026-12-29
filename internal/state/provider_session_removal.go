package state

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"kingdom/internal/sqlitex"
)

// ProviderSessionLedger knows which OpenCode sessions Kingdom created and can
// no longer continue. Kingdom continues a session only while the server that
// made it tracks it, or as the conversation of a step Resume would continue.
type ProviderSessionLedger struct {
	db  *sql.DB
	now func() time.Time
}

func NewProviderSessionLedger(db *sql.DB) *ProviderSessionLedger {
	return &ProviderSessionLedger{db: db, now: time.Now}
}

// RemovableSessions returns the sessions whose deletion Kingdom owes: those of
// deleted planning chats, those of settled planning requests, and those of
// ended runs that have finished settling. A failed or cancelled run that
// Resume can continue keeps the sessions of the attempts Resume would
// continue; one it never can releases them all.
func (l *ProviderSessionLedger) RemovableSessions(ctx context.Context) ([]string, error) {
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	removable, err := queryStrings(ctx, tx, `SELECT provider_session_id FROM provider_session_removals WHERE removed_at IS NULL
		UNION
		SELECT pr.provider_session_id FROM provider_requests pr
		JOIN planning_provider_invocations ppi ON ppi.planning_provider_invocation_id=pr.planning_invocation_id
		WHERE NOT EXISTS (SELECT 1 FROM provider_session_removals r WHERE r.provider_session_id=pr.provider_session_id)
		GROUP BY pr.provider_session_id HAVING MAX(ppi.invocation_state IN ('issued','open'))=0`)
	if err != nil {
		return nil, err
	}
	runs, err := queryStrings(ctx, tx, `SELECT wr.run_id FROM workflow_runs wr
		WHERE wr.run_status IN ('succeeded','failed','cancelled')
		AND EXISTS (SELECT 1 FROM provider_invocations pi JOIN provider_requests pr ON pr.run_invocation_id=pi.provider_invocation_id
			WHERE pi.run_id=wr.run_id AND NOT EXISTS (SELECT 1 FROM provider_session_removals r WHERE r.provider_session_id=pr.provider_session_id))
		AND NOT EXISTS (SELECT 1 FROM provider_invocations pi WHERE pi.run_id=wr.run_id AND pi.invocation_state IN ('issued','open'))
		AND NOT EXISTS (SELECT 1 FROM node_runs nr WHERE nr.run_id=wr.run_id AND nr.node_status IN ('starting','running'))
		AND NOT EXISTS (SELECT 1 FROM attempt_executions ae WHERE ae.run_id=wr.run_id
			AND ae.state IN ('committed_failure','committed_cancelled') AND ae.execution_mode='provider_backed'
			AND EXISTS (SELECT 1 FROM provider_invocations pi JOIN provider_requests pr ON pr.run_invocation_id=pi.provider_invocation_id WHERE pi.attempt_id=ae.attempt_id)
			AND NOT EXISTS (SELECT 1 FROM attempt_resume_checkpoints c WHERE c.source_attempt_id=ae.attempt_id))`)
	if err != nil {
		return nil, err
	}
	for _, runID := range runs {
		sessions, err := endedRunRemovableSessionsTx(ctx, tx, runID)
		if err != nil {
			// One unreadable run keeps its own sessions, never everyone's.
			slog.Warn("OpenCode sessions of a run kept", "run_id", runID, "error", err)
			continue
		}
		removable = append(removable, sessions...)
	}
	return removable, tx.Commit()
}

// endedRunRemovableSessionsTx returns the run's sessions not yet removed,
// except those Resume would continue. A run that is still settling, such as a
// cancelled run whose interrupted attempts are still projecting, keeps all.
func endedRunRemovableSessionsTx(ctx context.Context, tx *sql.Tx, runID string) ([]string, error) {
	blockers, err := cancelledRunReplayBlockersTx(ctx, tx, runID)
	if err != nil || len(blockers) != 0 {
		return nil, err
	}
	kept := map[string]bool{}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT run_status FROM workflow_runs WHERE run_id=?`, runID).Scan(&status); err != nil {
		return nil, err
	}
	if status != "succeeded" {
		plan, err := loadRunResumePlanTx(ctx, tx, runID)
		if err != nil {
			return nil, fmt.Errorf("load resume plan: %w", err)
		}
		if plan.Available() {
			for _, step := range plan.Steps {
				sessions, err := queryStrings(ctx, tx, `SELECT pr.provider_session_id FROM provider_requests pr
					JOIN provider_invocations pi ON pi.provider_invocation_id=pr.run_invocation_id WHERE pi.attempt_id=?`, step.SourceAttemptID)
				if err != nil {
					return nil, err
				}
				for _, sessionID := range sessions {
					kept[sessionID] = true
				}
			}
		}
	}
	sessions, err := queryStrings(ctx, tx, `SELECT DISTINCT pr.provider_session_id FROM provider_requests pr
		JOIN provider_invocations pi ON pi.provider_invocation_id=pr.run_invocation_id
		WHERE pi.run_id=? AND NOT EXISTS (SELECT 1 FROM provider_session_removals r WHERE r.provider_session_id=pr.provider_session_id)`, runID)
	if err != nil {
		return nil, err
	}
	removable := sessions[:0]
	for _, sessionID := range sessions {
		if !kept[sessionID] {
			removable = append(removable, sessionID)
		}
	}
	return removable, nil
}

// MarkSessionsRemoved records sessions that OpenCode no longer holds.
func (l *ProviderSessionLedger) MarkSessionsRemoved(ctx context.Context, sessionIDs []string) error {
	if len(sessionIDs) == 0 {
		return nil
	}
	removedAt := l.now().UTC().Format(time.RFC3339Nano)
	_, err := sqlitex.Transaction(ctx, l.db, func(ctx context.Context, tx *sql.Tx) error {
		for _, sessionID := range sessionIDs {
			if strings.TrimSpace(sessionID) == "" {
				return fmt.Errorf("provider session id is required")
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO provider_session_removals(provider_session_id,removed_at) VALUES(?,?)
				ON CONFLICT(provider_session_id) DO UPDATE SET removed_at=excluded.removed_at WHERE removed_at IS NULL`, sessionID, removedAt); err != nil {
				return err
			}
		}
		return nil
	}, sqlitex.Options{})
	if err != nil {
		return fmt.Errorf("record removed provider sessions: %w", err)
	}
	return nil
}

func queryStrings(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
