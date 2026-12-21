package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"kingdom/internal/core/openitems"
	"kingdom/internal/core/workflow"
)

// OpenItemStep is the latest settled answer of a step that raises or
// summarizes Open Items, with the step's role.
type OpenItemStep struct {
	openitems.StepOutput
	RequiredRole string
}

// Querier runs a read query on a database or inside a transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// OpenItemSteps returns, for each run, the latest settled answer of every
// plan, review, validation, and Open Items step, in one query. A review or
// validation answer counts whatever its verdict: one asking for rework still
// lists what needs a person.
func (s *Store) OpenItemSteps(ctx context.Context, runIDs []string) (map[string][]OpenItemStep, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store database is required")
	}
	return OpenItemSteps(ctx, s.db, runIDs)
}

// OpenItemSteps is Store.OpenItemSteps on q, so a caller can read it inside
// its own transaction.
func OpenItemSteps(ctx context.Context, q Querier, runIDs []string) (map[string][]OpenItemStep, error) {
	ids := compactTrimmedStrings(runIDs)
	result := make(map[string][]OpenItemStep, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	classes := []string{workflow.NodeClassPlanDrafting, workflow.NodeClassExecutionReview, workflow.NodeClassValidationGates, workflow.NodeClassOpenItems}
	args := make([]any, 0, len(ids)+len(classes))
	for _, id := range ids {
		args = append(args, id)
	}
	for _, class := range classes {
		args = append(args, class)
	}
	rows, err := q.QueryContext(ctx, `WITH ranked AS (
	SELECT ae.run_id, nr.node_id, wn.node_class,
	       nr.required_role,
	       pcs.structured_payload_json AS structured,
	       COALESCE(ae.committed_at, pcs.settled_at) AS committed_at,
	       ROW_NUMBER() OVER (PARTITION BY ae.run_id, nr.node_id ORDER BY `+LatestNodeAttemptOrderSQL+`) AS node_rank
	FROM attempt_executions ae
	JOIN node_runs nr ON nr.node_run_id = ae.node_run_id AND nr.run_id = ae.run_id
	JOIN workflow_runs wr ON wr.run_id = ae.run_id
	JOIN workflow_nodes wn ON wn.workflow_definition_id = wr.workflow_definition_id AND wn.node_id = nr.node_id
	JOIN provider_completion_settlements pcs ON pcs.settlement_id = ae.canonical_settlement_id AND pcs.outcome = 'success'
	WHERE ae.state IN ('committed_success', 'committed_failure')
	  AND ae.run_id IN (`+placeholders(len(ids))+`)
	  AND wn.node_class IN (`+placeholders(len(classes))+`)
)
SELECT run_id, node_id, node_class, required_role, structured, committed_at
FROM ranked WHERE node_rank = 1
ORDER BY run_id, node_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list open item steps: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var runID, committedAt string
		var step OpenItemStep
		if err := rows.Scan(&runID, &step.NodeID, &step.NodeClass, &step.RequiredRole, &step.StructuredJSON, &committedAt); err != nil {
			return nil, fmt.Errorf("scan open item step: %w", err)
		}
		// An unreadable time only makes a summary look older than the items;
		// it never hides an item.
		step.CommittedAt, _ = time.Parse(time.RFC3339Nano, committedAt)
		result[runID] = append(result[runID], step)
	}
	return result, rows.Err()
}

// OpenItemCounts returns how many Open Items each run shows.
func OpenItemCounts(ctx context.Context, q Querier, runIDs []string) (map[string]int, error) {
	steps, err := OpenItemSteps(ctx, q, runIDs)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(steps))
	for runID, runSteps := range steps {
		items, _ := openitems.List(StepOutputs(runSteps))
		counts[runID] = len(items)
	}
	return counts, nil
}

// StepOutputs returns the answers of steps.
func StepOutputs(steps []OpenItemStep) []openitems.StepOutput {
	outputs := make([]openitems.StepOutput, 0, len(steps))
	for _, step := range steps {
		outputs = append(outputs, step.StepOutput)
	}
	return outputs
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}
