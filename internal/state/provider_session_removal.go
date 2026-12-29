package state

import (
	"context"
	"database/sql"
	"fmt"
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
// deleted planning chats, and those whose every request has settled where no
// run that used them can still resume them. A run's sessions wait until the
// run ends, since only an ended run can be resumed, and a failed or cancelled
// run keeps the sessions of the attempts its Resume would continue.
func (l *ProviderSessionLedger) RemovableSessions(ctx context.Context) ([]string, error) {
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	owed, err := querySessionIDs(ctx, tx, `SELECT provider_session_id FROM provider_session_removals WHERE removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	settled, err := querySessionIDs(ctx, tx, `SELECT pr.provider_session_id FROM provider_requests pr
		LEFT JOIN provider_invocations pi ON pi.provider_invocation_id=pr.run_invocation_id
		LEFT JOIN workflow_runs wr ON wr.run_id=pi.run_id
		LEFT JOIN planning_provider_invocations ppi ON ppi.planning_provider_invocation_id=pr.planning_invocation_id
		WHERE NOT EXISTS (SELECT 1 FROM provider_session_removals r WHERE r.provider_session_id=pr.provider_session_id)
		GROUP BY pr.provider_session_id
		HAVING MIN(COALESCE(CASE
			WHEN pr.run_invocation_id IS NOT NULL THEN pi.invocation_state NOT IN ('issued','open') AND wr.run_status IN ('succeeded','failed','cancelled')
			ELSE ppi.invocation_state NOT IN ('issued','open') END, 0))=1`)
	if err != nil {
		return nil, err
	}
	kept, err := resumeSourceSessionsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	removable := owed
	for _, sessionID := range settled {
		if !kept[sessionID] {
			removable = append(removable, sessionID)
		}
	}
	return removable, tx.Commit()
}

// resumeSourceSessionsTx returns the sessions of every attempt that the Resume
// of a failed or cancelled run would continue.
func resumeSourceSessionsTx(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	runs, err := querySessionIDs(ctx, tx, `SELECT run_id FROM workflow_runs WHERE run_status IN ('failed','cancelled')
		AND EXISTS (SELECT 1 FROM provider_invocations pi JOIN provider_requests pr ON pr.run_invocation_id=pi.provider_invocation_id
			WHERE pi.run_id=workflow_runs.run_id
			AND NOT EXISTS (SELECT 1 FROM provider_session_removals r WHERE r.provider_session_id=pr.provider_session_id))`)
	if err != nil {
		return nil, err
	}
	kept := map[string]bool{}
	for _, runID := range runs {
		plan, err := loadRunResumePlanTx(ctx, tx, runID)
		if err != nil {
			return nil, fmt.Errorf("load resume plan of run %s: %w", runID, err)
		}
		for _, step := range plan.Steps {
			if step.SourceAttemptID == "" {
				continue
			}
			sessions, err := querySessionIDs(ctx, tx, `SELECT pr.provider_session_id FROM provider_requests pr
				JOIN provider_invocations pi ON pi.provider_invocation_id=pr.run_invocation_id WHERE pi.attempt_id=?`, step.SourceAttemptID)
			if err != nil {
				return nil, err
			}
			for _, sessionID := range sessions {
				kept[sessionID] = true
			}
		}
	}
	return kept, nil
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

func querySessionIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
