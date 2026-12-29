package orchestration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/state"
)

// observeRunningAttempts records a telemetry snapshot of each running
// provider-backed attempt. It never ends an attempt: the provider request
// stops itself once it has been silent beyond its limit.
func (o *orchestrationLoop) observeRunningAttempts(ctx context.Context, run runSnapshot, latest map[string]nodeAttempt, now string) error {
	nowTime, err := time.Parse(time.RFC3339, now)
	if err != nil {
		nowTime = o.now().UTC()
		now = nowTime.Format(time.RFC3339)
	}
	for _, attempt := range latest {
		if attempt.NodeStatus != "running" || attempt.ExecutionMode != executionstore.ExecutionModeProviderBacked || observationSkipsDurableState(attempt.DurableState) {
			continue
		}
		attemptID := composeAttemptID(run.RunID, attempt.NodeID, attempt.Attempt)
		if err := o.emitRunningAttemptObservationIfNeeded(ctx, run, attempt, attemptID, now, nowTime); err != nil {
			return err
		}
	}
	return nil
}

func (o *orchestrationLoop) emitRunningAttemptObservationIfNeeded(ctx context.Context, run runSnapshot, attempt nodeAttempt, attemptID, now string, nowTime time.Time) error {
	const observationInterval = 3 * time.Second

	var latestObservationAt sql.NullString
	if err := o.db.QueryRowContext(ctx,
		`SELECT MAX(created_at)
		 FROM events
		 WHERE attempt_id = ? AND event_type = 'attempt.progress' AND reason_code = 'runtime_observation'`,
		attemptID,
	).Scan(&latestObservationAt); err != nil {
		return err
	}
	if latestObservationAt.Valid {
		if observedAt, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(latestObservationAt.String)); parseErr == nil {
			if nowTime.Sub(observedAt.UTC()) < observationInterval {
				return nil
			}
		}
	}

	diagnostics := o.collectAttemptExecutionDiagnostics(ctx, attemptID, o.preferredAttemptSessionID(ctx, attemptID), now)
	payloadRaw, err := marshalExecutionAttemptEventPayload(attemptID, attempt.NodeID, attempt.NodeRunID, attempt.Attempt, "runtime_observation", map[string]any{
		"execution_diagnostics": diagnostics,
	})
	if err != nil {
		return fmt.Errorf("marshal runtime observation payload: %w", err)
	}

	o.eventSeqMu.Lock()
	defer o.eventSeqMu.Unlock()
	_, err = o.events.Ingest(ctx, state.AttemptEventIngestionRequest{
		EventID:         fmt.Sprintf("evt_orch_%s_%s_%d_observe_%d", sanitizeFileToken(run.RunID), sanitizeFileToken(attempt.NodeID), attempt.Attempt, nowTime.Unix()),
		RunID:           run.RunID,
		NodeRunID:       sql.NullString{String: attempt.NodeRunID, Valid: strings.TrimSpace(attempt.NodeRunID) != ""},
		AttemptID:       attemptID,
		SchemaVersion:   "v1",
		EventType:       "attempt.progress",
		Seq:             o.nextEventSeq(ctx, attemptID),
		PayloadJSON:     string(payloadRaw),
		ActorID:         "runtime_orchestrator",
		RoleID:          attempt.RequiredRole,
		AuthoritySource: "runtime.orchestrator",
		ReasonCode:      "runtime_observation",
		ReasonText:      "running attempt telemetry snapshot",
		CorrelationID:   "corr_orch_" + run.RunID,
		CausationID:     fmt.Sprintf("caus_orch_%s_%s_observation", run.RunID, attempt.NodeRunID),
		CreatedAt:       now,
	})
	return err
}

func observationSkipsDurableState(state string) bool {
	switch strings.TrimSpace(state) {
	case "terminal_observed", "committed_success", "committed_failure", "committed_cancelled":
		return true
	default:
		return false
	}
}

// collectAttemptExecutionDiagnostics reports what the durable record shows
// about the attempt's provider request, which is all a shared server lets
// Kingdom observe without a stream of its own.
func (o *orchestrationLoop) collectAttemptExecutionDiagnostics(ctx context.Context, attemptID, sessionID, observedAt string) map[string]any {
	diagnostics := map[string]any{
		"attempt_id":  strings.TrimSpace(attemptID),
		"session_id":  strings.TrimSpace(sessionID),
		"observed_at": strings.TrimSpace(observedAt),
	}
	if strings.TrimSpace(attemptID) == "" || o == nil || o.db == nil {
		return diagnostics
	}
	var dispatched, admissionClosed sql.NullBool
	err := o.db.QueryRowContext(ctx, `SELECT pr.dispatch_issued_at IS NOT NULL, pr.admission_closed_at IS NOT NULL
		FROM attempt_executions ae JOIN provider_requests pr ON pr.run_invocation_id = ae.active_provider_invocation_id
		WHERE ae.attempt_id = ?`, attemptID).Scan(&dispatched, &admissionClosed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		diagnostics["request_error"] = err.Error()
	default:
		diagnostics["request_dispatched"] = dispatched.Bool
		diagnostics["request_admission_closed"] = admissionClosed.Bool
	}
	return diagnostics
}
