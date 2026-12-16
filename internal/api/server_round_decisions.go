package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/core/workflow"
	"kingdom/internal/state"
)

// handleCreateRoundDecision records the Operator's answer for a gate that used
// all its rounds under Stop and Ask Me. Stopping the run instead is a cancel.
func (s *Server) handleCreateRoundDecision(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if !s.runExists(r.Context(), runID) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", "api.create_round_decision", map[string]any{"run_id": runID})
		return
	}
	var req gen.CreateRoundDecisionRequest
	if err := decodeStrictJSON(r, &req); err != nil {
		s.writeBadRequest(w, err.Error())
		return
	}
	actorID, roleID, ok := s.requirePrincipal(w, r, "api.create_round_decision")
	if !ok {
		return
	}
	createdAt := s.now().UTC().Format(time.RFC3339)
	decisionID := s.idGenerator("round_decision")
	gate, err := s.transitionService.RecordRoundDecision(r.Context(), state.RecordRoundDecisionRequest{
		DecisionID: decisionID,
		RunID:      runID,
		Decision:   state.RoundDecision(req.Decision),
		ActorID:    actorID,
		RoleID:     roleID,
		CreatedAt:  createdAt,
	})
	if errors.Is(err, state.ErrNoRoundDecisionPending) {
		writeCanonicalError(w, http.StatusConflict, errorcatalog.CodeDependencyBlocked, "run is not waiting for a round decision", "api.create_round_decision", map[string]any{"run_id": runID})
		return
	}
	if err != nil {
		s.writeInternalError(w, "record round decision failed")
		return
	}
	writeJSON(w, http.StatusCreated, gen.RoundDecisionResult{
		DecisionId: decisionID,
		RunId:      runID,
		Gate:       gen.RoundDecisionGate(gate),
		Decision:   gen.RoundDecisionResultDecision(req.Decision),
		CreatedAt:  mustParseRFC3339(createdAt),
	})
}

// roundDecisionGate reports the gate a running run waits on, if any.
func roundDecisionGate(status, awaitingRoundDecision string) *gen.RoundDecisionGate {
	if status != "running" || awaitingRoundDecision == "" {
		return nil
	}
	gate := gen.RoundDecisionGate(awaitingRoundDecision)
	return &gate
}

// roundDecisionRequest describes the decision a run waits on: the gate, the
// rounds it used, and the attempts of its last round that asked for changes.
func roundDecisionRequest(ctx context.Context, q sqlReadQuerier, runID string, gate gen.RoundDecisionGate, settings workflow.LoopSettings) (*gen.RoundDecisionRequest, error) {
	rounds := settings.MaxExecutionReviewCycles + settings.ReviewDecisions.ExtraRounds
	if gate == gen.ValidationGates {
		rounds = settings.MaxValidationReworkCycles + settings.ValidationDecisions.ExtraRounds
	}
	rows, err := q.QueryContext(ctx, `
WITH findings AS (
  SELECT ae.attempt_id, nr.node_id, nr.wave
  FROM attempt_executions ae
  JOIN node_runs nr ON nr.node_run_id = ae.node_run_id AND nr.run_id = ae.run_id
  JOIN workflow_runs wr ON wr.run_id = nr.run_id
  JOIN workflow_nodes wn ON wn.workflow_definition_id = wr.workflow_definition_id AND wn.node_id = nr.node_id
  WHERE nr.run_id = ? AND wn.node_class = ? AND ae.state = 'committed_failure' AND nr.superseded_at IS NULL
    AND ae.failure_code IN ('execution_review_rework', 'validation_gate_rework')
)
SELECT attempt_id FROM findings
WHERE wave = (SELECT MAX(wave) FROM findings)
ORDER BY node_id`, runID, string(gate))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	attemptIDs := make([]string, 0, 2)
	for rows.Next() {
		var attemptID string
		if err := rows.Scan(&attemptID); err != nil {
			return nil, err
		}
		attemptIDs = append(attemptIDs, attemptID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &gen.RoundDecisionRequest{Gate: gate, Rounds: rounds, FindingAttemptIds: attemptIDs}, nil
}
