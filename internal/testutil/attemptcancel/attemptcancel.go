// Package attemptcancel queues an attempt cancellation with the rows a run transition writes, for tests of the code
// that publishes and settles cancellations. In production only the state transitions queue one, after checking that
// the attempt needs a provider stop; this seed skips that check.
package attemptcancel

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"kingdom/internal/execution/providerrequest"
)

// Request is one cancellation of a recorded attempt. ReasonCode defaults to run_terminalized, ReasonText to the
// reason code and At to now, as in a run transition.
type Request struct {
	ID         string
	AttemptID  string
	ReasonCode string
	ReasonText string
	At         string
}

// Queue closes the attempt's request admission and queues its cancellation, addressed to the attempt's session, in one
// transaction. A second request with the same ID changes nothing.
func Queue(t testing.TB, db *sql.DB, req Request) {
	t.Helper()
	reasonCode := strings.TrimSpace(req.ReasonCode)
	if reasonCode == "" {
		reasonCode = "run_terminalized"
	}
	reasonText := strings.TrimSpace(req.ReasonText)
	if reasonText == "" {
		reasonText = reasonCode
	}
	at := strings.TrimSpace(req.At)
	if at == "" {
		at = time.Now().UTC().Format(time.RFC3339)
	}
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin attempt cancellation: %v", err)
	}
	defer tx.Rollback()
	var runID, nodeRunID, sessionID string
	if err := tx.QueryRowContext(ctx, `SELECT run_id, node_run_id, session_ref FROM attempt_executions WHERE attempt_id = ?`, req.AttemptID).Scan(&runID, &nodeRunID, &sessionID); err != nil {
		t.Fatalf("load attempt %q to cancel: %v", req.AttemptID, err)
	}
	if err := providerrequest.CloseAttemptAdmissionTx(ctx, tx, req.AttemptID, at); err != nil {
		t.Fatalf("close admission of attempt %q: %v", req.AttemptID, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO attempt_cancel_outbox (cancel_outbox_id, attempt_id, run_id, node_run_id, session_id, reason_code, reason_text, requested_at, status, handoff_state, publish_attempts, last_error, created_at, updated_at, published_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'pending', 'cancellation_requested', 0, '', ?, ?, NULL)`,
		req.ID, req.AttemptID, runID, nodeRunID, sessionID, reasonCode, reasonText, at, at, at,
	); err != nil {
		t.Fatalf("queue cancellation %q: %v", req.ID, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit cancellation %q: %v", req.ID, err)
	}
}
