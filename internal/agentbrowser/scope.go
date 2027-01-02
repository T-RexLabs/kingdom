package agentbrowser

// Scope is what a browser belongs to: a run, whose agents, and the planner
// turns that open it, look at its pages; or a planning session, whose
// planner opens web pages of its own. Exactly one is set.
type Scope struct {
	RunID             string
	PlanningSessionID string
}

// RunScope is a run's browser.
func RunScope(runID string) Scope { return Scope{RunID: runID} }

// PlanningScope is a planning session's own browser.
func PlanningScope(planningSessionID string) Scope {
	return Scope{PlanningSessionID: planningSessionID}
}

// valid reports a scope that names exactly one owner of a browser.
func (s Scope) valid() bool { return (s.RunID == "") != (s.PlanningSessionID == "") }
