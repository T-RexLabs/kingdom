package api

import (
	"context"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/openitems"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/state"
)

// loadRunOpenItems builds each run's Open Items from its steps' settled
// answers, with the latest planning session started from each, in one query
// each for all runs.
func loadRunOpenItems(ctx context.Context, q executionstore.Querier, runIDs []string) (map[string]gen.RunOpenItems, error) {
	steps, err := executionstore.OpenItemSteps(ctx, q, runIDs)
	if err != nil {
		return nil, err
	}
	sessions, err := state.OpenItemPlanningSessions(ctx, q, runIDs)
	if err != nil {
		return nil, err
	}
	result := make(map[string]gen.RunOpenItems, len(runIDs))
	for _, runID := range runIDs {
		roles := make(map[string]string, len(steps[runID]))
		for _, step := range steps[runID] {
			roles[step.NodeID] = step.RequiredRole
		}
		items, summarized := openitems.List(executionstore.StepOutputs(steps[runID]))
		open := gen.RunOpenItems{Items: make([]gen.RunOpenItem, 0, len(items)), Summarized: summarized}
		for _, item := range items {
			sources := make([]gen.RunOpenItemSource, 0, len(item.RaisedBy))
			for _, nodeID := range item.RaisedBy {
				sources = append(sources, gen.RunOpenItemSource{NodeId: nodeID, RequiredRole: roles[nodeID]})
			}
			presented := gen.RunOpenItem{Text: item.Text, RaisedBy: sources}
			if sessionID, ok := sessions[runID][item.Text]; ok {
				presented.PlanningSessionId = &sessionID
			}
			open.Items = append(open.Items, presented)
		}
		result[runID] = open
	}
	return result, nil
}

// fillOpenItemCounts sets each summary's Open Item count.
func fillOpenItemCounts(ctx context.Context, q executionstore.Querier, summaries []gen.RunSummary) error {
	runIDs := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		runIDs = append(runIDs, summary.RunId)
	}
	counts, err := executionstore.OpenItemCounts(ctx, q, runIDs)
	if err != nil {
		return err
	}
	for i := range summaries {
		summaries[i].OpenItemCount = counts[summaries[i].RunId]
	}
	return nil
}
