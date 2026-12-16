package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"kingdom/internal/core/rolecomm"
	"kingdom/internal/core/workflow"
)

// RoundDecision is the Operator's answer when a review or validation gate has
// used its rounds under Stop and Ask Me.
type RoundDecision string

const (
	RoundDecisionContinue     RoundDecision = "continue"
	RoundDecisionOneMoreRound RoundDecision = "one_more_round"
)

// ErrNoRoundDecisionPending is returned when a run is not waiting for a round
// decision.
var ErrNoRoundDecisionPending = errors.New("run is not waiting for a round decision")

// loadRoundDecisions adds the Operator's recorded answers to settings.
func loadRoundDecisions(ctx context.Context, q sqlQuerier, runID string, settings *workflow.LoopSettings) error {
	rows, err := q.QueryContext(ctx, `
SELECT node_class,
       SUM(CASE WHEN decision = 'one_more_round' THEN 1 ELSE 0 END),
       MAX(CASE WHEN decision = 'continue' THEN 1 ELSE 0 END)
FROM run_round_decisions
WHERE run_id = ?
GROUP BY node_class`, runID)
	if err != nil {
		return fmt.Errorf("load round decisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var nodeClass string
		var decisions workflow.RoundDecisions
		var continued int
		if err := rows.Scan(&nodeClass, &decisions.ExtraRounds, &continued); err != nil {
			return fmt.Errorf("load round decisions: %w", err)
		}
		decisions.Continued = continued != 0
		switch nodeClass {
		case workflow.NodeClassExecutionReview:
			settings.ReviewDecisions = decisions
		case workflow.NodeClassValidationGates:
			settings.ValidationDecisions = decisions
		}
	}
	return rows.Err()
}

type roundDecisionEvent struct {
	RunID      string
	NodeClass  string
	Decision   string
	ActorID    string
	RoleID     string
	ReasonCode string
	ReasonText string
	OccurredAt string
}

// appendRoundDecisionEventTx records a round decision request or answer as
// an approval.recorded event, so it is audited and reaches the run page and
// the run lists like plan and final decisions do.
func (s *TransitionService) appendRoundDecisionEventTx(ctx context.Context, tx *sql.Tx, event roundDecisionEvent) error {
	attemptID := "run:" + event.RunID + ":round_decision"
	seq, err := nextEventSeqTx(ctx, tx, attemptID)
	if err != nil {
		return fmt.Errorf("allocate round decision event sequence: %w", err)
	}
	payload, err := json.Marshal(map[string]any{"run_id": event.RunID, "gate": event.NodeClass, "decision": event.Decision})
	if err != nil {
		return fmt.Errorf("encode round decision event: %w", err)
	}
	causation := fmt.Sprintf("caus_round_decision_%s_%d", event.RunID, seq)
	return appendAttemptEventTx(ctx, tx, s.eventSchemas, rolecomm.Policy{}, AttemptEventIngestionRequest{
		EventID:         fmt.Sprintf("evt_round_decision_%s_%d", event.RunID, seq),
		RunID:           event.RunID,
		AttemptID:       attemptID,
		SchemaVersion:   "v1",
		EventType:       RunCollectionEventTypeApprovalRecorded,
		Seq:             seq,
		PayloadJSON:     string(payload),
		ActorID:         event.ActorID,
		RoleID:          event.RoleID,
		AuthoritySource: "state.round_decision",
		ReasonCode:      event.ReasonCode,
		ReasonText:      event.ReasonText,
		CorrelationID:   "corr_round_decision_" + event.RunID,
		CausationID:     causation,
		CreatedAt:       event.OccurredAt,
	}, attemptEventAppendOptions{})
}
