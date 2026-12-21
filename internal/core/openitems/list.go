package openitems

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"kingdom/internal/core/workflow"
)

// RaisingClasses are the steps whose Open Items reach the Operator, in the
// order the items are listed. The review also lists Open Items, so they are
// neither reasons for rework nor forwarded to the builder, but it reads the
// work without running it: in live runs every item only it raised was a check
// it could not run, and every real one the plan or a validator raised too.
var RaisingClasses = []string{workflow.NodeClassPlanDrafting, workflow.NodeClassValidationGates}

// StepOutput is the latest successful settled answer of one step.
type StepOutput struct {
	NodeID         string
	NodeClass      string
	StructuredJSON string
	// CommittedAt orders the summary against the items it summarized.
	CommittedAt time.Time
}

// Raised is an Open Item one step raised, with an id that is stable for that
// answer: the step's node id and the item's position.
type Raised struct {
	ID     string
	NodeID string
	Text   string
}

// Item is one Open Item shown to the Operator and the steps that raised it.
type Item struct {
	Text     string
	RaisedBy []string
}

// RaisedItems returns every raised item: plan first, then review, then
// validation, each step's items in its own order.
func RaisedItems(outputs []StepOutput) []Raised {
	steps := make([]StepOutput, 0, len(outputs))
	for _, output := range outputs {
		if slices.Contains(RaisingClasses, output.NodeClass) {
			steps = append(steps, output)
		}
	}
	slices.SortStableFunc(steps, func(a, b StepOutput) int {
		if d := slices.Index(RaisingClasses, a.NodeClass) - slices.Index(RaisingClasses, b.NodeClass); d != 0 {
			return d
		}
		return strings.Compare(a.NodeID, b.NodeID)
	})
	var raised []Raised
	for _, step := range steps {
		var payload struct {
			OpenItems []string `json:"open_items"`
		}
		if json.Unmarshal([]byte(step.StructuredJSON), &payload) != nil {
			continue
		}
		for i, text := range payload.OpenItems {
			raised = append(raised, Raised{ID: fmt.Sprintf("%s-%d", step.NodeID, i+1), NodeID: step.NodeID, Text: text})
		}
	}
	return raised
}

// List returns the Open Items to show and whether the Open Items step
// summarized them. Without a current summary, each raised item is shown as
// its step raised it. A summary never loses an item: raised items it does not
// cover are added as raised, and its items that cover none are left out.
func List(outputs []StepOutput) ([]Item, bool) {
	raised := RaisedItems(outputs)
	if len(raised) == 0 {
		return nil, false
	}
	summary, ok := currentSummary(outputs)
	if !ok {
		items := make([]Item, 0, len(raised))
		for _, r := range raised {
			items = append(items, Item{Text: r.Text, RaisedBy: []string{r.NodeID}})
		}
		return items, false
	}
	byID := make(map[string]Raised, len(raised))
	for _, r := range raised {
		byID[r.ID] = r
	}
	covered := make(map[string]bool, len(raised))
	var items []Item
	for _, s := range summary {
		item := Item{Text: s.Text}
		for _, id := range s.Covers {
			r, ok := byID[id]
			if !ok {
				continue
			}
			covered[id] = true
			if !slices.Contains(item.RaisedBy, r.NodeID) {
				item.RaisedBy = append(item.RaisedBy, r.NodeID)
			}
		}
		// An item that covers no raised item adds nothing the raised items,
		// shown below when uncovered, do not already say.
		if len(item.RaisedBy) > 0 {
			items = append(items, item)
		}
	}
	for _, r := range raised {
		if !covered[r.ID] {
			items = append(items, Item{Text: r.Text, RaisedBy: []string{r.NodeID}})
		}
	}
	return items, true
}

// currentSummary returns the summary's items when the Open Items step settled
// after every step whose items it summarized.
func currentSummary(outputs []StepOutput) ([]Summarized, bool) {
	var summary *StepOutput
	var latestRaised time.Time
	for i, output := range outputs {
		switch {
		case output.NodeClass == workflow.NodeClassOpenItems:
			summary = &outputs[i]
		case slices.Contains(RaisingClasses, output.NodeClass) && output.CommittedAt.After(latestRaised):
			latestRaised = output.CommittedAt
		}
	}
	if summary == nil || summary.CommittedAt.Before(latestRaised) {
		return nil, false
	}
	var payload struct {
		OpenItems []Summarized `json:"open_items"`
	}
	if json.Unmarshal([]byte(summary.StructuredJSON), &payload) != nil || len(payload.OpenItems) == 0 {
		return nil, false
	}
	return payload.OpenItems, true
}
