package workflow

import (
	"fmt"
	"strings"
)

// WhenRoundsRunOut is what a run does when a review or validation gate has
// used all its rework rounds and the builder has acted on its last findings.
type WhenRoundsRunOut string

const (
	// PassAndContinue does not run the gate again for the rest of the run.
	PassAndContinue WhenRoundsRunOut = "pass_and_continue"
	// StopAndAsk pauses the run so the Operator decides.
	StopAndAsk WhenRoundsRunOut = "stop_and_ask"
	// KeepGoing has no round limit: the gate runs until it approves.
	KeepGoing WhenRoundsRunOut = "keep_going"
)

// ParseWhenRoundsRunOut accepts the three stored values.
func ParseWhenRoundsRunOut(value string) (WhenRoundsRunOut, error) {
	switch choice := WhenRoundsRunOut(strings.TrimSpace(value)); choice {
	case PassAndContinue, StopAndAsk, KeepGoing:
		return choice, nil
	default:
		return "", fmt.Errorf("when_rounds_run_out must be pass_and_continue, stop_and_ask, or keep_going")
	}
}

// LoopSettings are a run's review and validation round limits. A limit is
// zero only when the run has no gate of that class.
type LoopSettings struct {
	WhenRoundsRunOut          WhenRoundsRunOut
	HasExecutionReview        bool
	HasValidationGates        bool
	MaxExecutionReviewCycles  int
	MaxValidationReworkCycles int
	ReviewDecisions           RoundDecisions
	ValidationDecisions       RoundDecisions
}

// RoundDecisions are the Operator's answers for one gate class under
// StopAndAsk.
type RoundDecisions struct {
	// ExtraRounds is how many times the Operator chose One More Round.
	ExtraRounds int
	// Continued is set once the Operator chose to continue without the gate;
	// it covers the gate for the rest of the run.
	Continued bool
}

type LoopSettingsOverrides struct {
	WhenRoundsRunOut          *WhenRoundsRunOut
	MaxExecutionReviewCycles  *int
	MaxValidationReworkCycles *int
}

// ResolveRunLoopSettings applies a run's overrides to the round limits its
// compiled workflow definition carries.
func ResolveRunLoopSettings(definition Definition, overrides LoopSettingsOverrides) LoopSettings {
	settings := LoopSettings{
		WhenRoundsRunOut:   PassAndContinue,
		HasExecutionReview: definitionHasNodeClass(definition.Nodes, NodeClassExecutionReview),
		HasValidationGates: definitionHasNodeClass(definition.Nodes, NodeClassValidationGates),
	}
	if overrides.WhenRoundsRunOut != nil {
		settings.WhenRoundsRunOut = *overrides.WhenRoundsRunOut
	}
	if settings.HasExecutionReview {
		settings.MaxExecutionReviewCycles = firstSetInt(overrides.MaxExecutionReviewCycles, definition.Metadata.MaxExecutionReviewCycles)
	}
	if settings.HasValidationGates {
		settings.MaxValidationReworkCycles = firstSetInt(overrides.MaxValidationReworkCycles, definition.Metadata.MaxValidationReworkCycles)
	}
	return settings
}

func firstSetInt(values ...*int) int {
	for _, value := range values {
		if value != nil {
			return *value
		}
	}
	return 0
}

// GateAtLimit is what Kingdom does with a review or validation gate that has
// become ready again.
type GateAtLimit int

const (
	// GateRuns dispatches the gate normally.
	GateRuns GateAtLimit = iota
	// GateNotRerun settles the gate without running it: it has used all its
	// rounds and the builder has acted on its last findings.
	GateNotRerun
	// GateAsks leaves the gate waiting for the Operator's decision.
	GateAsks
)

// GateAtLimitFor decides whether a ready gate of nodeClass runs, given the
// rework rounds that gate requested before this wave. A gate's first wave
// always runs, because its limit is at least 1.
func GateAtLimitFor(settings LoopSettings, nodeClass string, failedRoundsBefore int) GateAtLimit {
	if settings.WhenRoundsRunOut == KeepGoing {
		return GateRuns
	}
	limit, ok := roundLimit(settings, nodeClass)
	if !ok || failedRoundsBefore < limit {
		return GateRuns
	}
	if settings.WhenRoundsRunOut == StopAndAsk && !settings.DecisionsFor(nodeClass).Continued {
		return GateAsks
	}
	return GateNotRerun
}

// CanQueueExecutionReviewRework reports whether a review that requested its
// failedReviewCycles-th rework sends the work back to the builder. The builder
// always acts on the round that reaches the limit.
func CanQueueExecutionReviewRework(settings LoopSettings, failedReviewCycles int) (bool, bool) {
	return canQueueRework(settings, NodeClassExecutionReview, failedReviewCycles)
}

// CanQueueValidationRework is CanQueueExecutionReviewRework for validation.
func CanQueueValidationRework(settings LoopSettings, failedValidationWaves int) (bool, bool) {
	return canQueueRework(settings, NodeClassValidationGates, failedValidationWaves)
}

func canQueueRework(settings LoopSettings, nodeClass string, failedRounds int) (bool, bool) {
	limit, ok := roundLimit(settings, nodeClass)
	if !ok {
		return false, true
	}
	if settings.WhenRoundsRunOut == KeepGoing || failedRounds <= limit {
		return true, false
	}
	return false, true
}

// roundLimit is a gate class's limit plus the extra rounds the Operator gave.
func roundLimit(settings LoopSettings, nodeClass string) (int, bool) {
	extra := settings.DecisionsFor(nodeClass).ExtraRounds
	switch strings.TrimSpace(nodeClass) {
	case NodeClassExecutionReview:
		return settings.MaxExecutionReviewCycles + extra, settings.HasExecutionReview
	case NodeClassValidationGates:
		return settings.MaxValidationReworkCycles + extra, settings.HasValidationGates
	default:
		return 0, false
	}
}

// DecisionsFor returns the Operator's answers for nodeClass.
func (settings LoopSettings) DecisionsFor(nodeClass string) RoundDecisions {
	switch strings.TrimSpace(nodeClass) {
	case NodeClassExecutionReview:
		return settings.ReviewDecisions
	case NodeClassValidationGates:
		return settings.ValidationDecisions
	default:
		return RoundDecisions{}
	}
}

// LoopCapAutoSuccessReasonCode is the reason code recorded when a gate is not
// run again after its round limit.
func LoopCapAutoSuccessReasonCode(nodeClass string) string {
	switch strings.TrimSpace(nodeClass) {
	case NodeClassExecutionReview:
		return "execution_review_cap_auto_succeeded"
	case NodeClassValidationGates:
		return "validation_gate_cap_auto_succeeded"
	default:
		return ""
	}
}

func IsLoopCapAutoSuccessReasonCode(nodeClass, reasonCode string) bool {
	return strings.TrimSpace(reasonCode) == LoopCapAutoSuccessReasonCode(nodeClass)
}
