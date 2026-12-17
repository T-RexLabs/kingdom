package workflow

import "testing"

func TestGateAtLimitForRunsUntilTheLimitThenNotRerun(t *testing.T) {
	cases := []struct {
		name       string
		settings   LoopSettings
		nodeClass  string
		failed     int
		wantAction GateAtLimit
	}{
		{"review below limit runs", LoopSettings{WhenRoundsRunOut: PassAndContinue, HasExecutionReview: true, MaxExecutionReviewCycles: 2}, NodeClassExecutionReview, 1, GateRuns},
		{"review at limit is not rerun", LoopSettings{WhenRoundsRunOut: PassAndContinue, HasExecutionReview: true, MaxExecutionReviewCycles: 2}, NodeClassExecutionReview, 2, GateNotRerun},
		{"review past limit is not rerun", LoopSettings{WhenRoundsRunOut: PassAndContinue, HasExecutionReview: true, MaxExecutionReviewCycles: 2}, NodeClassExecutionReview, 3, GateNotRerun},
		{"first review always runs", LoopSettings{WhenRoundsRunOut: PassAndContinue, HasExecutionReview: true, MaxExecutionReviewCycles: 1}, NodeClassExecutionReview, 0, GateRuns},
		{"validation at limit is not rerun", LoopSettings{WhenRoundsRunOut: PassAndContinue, HasValidationGates: true, MaxValidationReworkCycles: 1}, NodeClassValidationGates, 1, GateNotRerun},
		{"keep going always runs", LoopSettings{WhenRoundsRunOut: KeepGoing, HasExecutionReview: true, MaxExecutionReviewCycles: 1}, NodeClassExecutionReview, 8, GateRuns},
		{"other classes always run", LoopSettings{WhenRoundsRunOut: PassAndContinue, HasExecutionReview: true, MaxExecutionReviewCycles: 1}, NodeClassDelegatedExecution, 3, GateRuns},
	}
	for _, tc := range cases {
		if got := GateAtLimitFor(tc.settings, tc.nodeClass, tc.failed); got != tc.wantAction {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.wantAction)
		}
	}
}

func TestBuilderActsOnTheRoundThatReachesTheLimit(t *testing.T) {
	settings := LoopSettings{WhenRoundsRunOut: PassAndContinue, HasExecutionReview: true, HasValidationGates: true, MaxExecutionReviewCycles: 1, MaxValidationReworkCycles: 1}
	for _, queue := range []func(LoopSettings, int) (bool, bool){CanQueueExecutionReviewRework, CanQueueValidationRework} {
		if queued, capReached := queue(settings, 1); !queued || capReached {
			t.Fatalf("the round that reaches the limit must go back to the builder, got queued=%t capReached=%t", queued, capReached)
		}
		if queued, capReached := queue(settings, 2); queued || !capReached {
			t.Fatalf("a round past the limit must not go back, got queued=%t capReached=%t", queued, capReached)
		}
	}
	settings.WhenRoundsRunOut = KeepGoing
	if queued, _ := CanQueueExecutionReviewRework(settings, 7); !queued {
		t.Fatal("keep going must always send the work back")
	}
}

func TestResolveRunLoopSettingsUsesOverridesThenTheWorkflowDefault(t *testing.T) {
	definition := Definition{
		Nodes:    []Node{{NodeID: "builder", NodeClass: NodeClassDelegatedExecution}, {NodeID: "review", NodeClass: NodeClassExecutionReview}, {NodeID: "validation", NodeClass: NodeClassValidationGates}},
		Metadata: Metadata{MaxExecutionReviewCycles: refInt(5), MaxValidationReworkCycles: refInt(7)},
	}
	settings := ResolveRunLoopSettings(definition, LoopSettingsOverrides{MaxExecutionReviewCycles: refInt(3)})
	if settings.MaxExecutionReviewCycles != 3 || settings.MaxValidationReworkCycles != 7 || settings.WhenRoundsRunOut != PassAndContinue {
		t.Fatalf("got %+v", settings)
	}
	keepGoing := KeepGoing
	settings = ResolveRunLoopSettings(Definition{Nodes: definition.Nodes[:1]}, LoopSettingsOverrides{WhenRoundsRunOut: &keepGoing, MaxExecutionReviewCycles: refInt(3)})
	if settings.HasExecutionReview || settings.MaxExecutionReviewCycles != 0 || settings.MaxValidationReworkCycles != 0 {
		t.Fatalf("a run without gates has no limits, got %+v", settings)
	}
}

func TestParseWhenRoundsRunOutRejectsUnknownChoices(t *testing.T) {
	for _, value := range []string{"pass_and_continue", "stop_and_ask", "keep_going"} {
		if _, err := ParseWhenRoundsRunOut(value); err != nil {
			t.Fatalf("%s: %v", value, err)
		}
	}
	if _, err := ParseWhenRoundsRunOut("run_until_all_approve"); err == nil {
		t.Fatal("expected an unknown choice to be rejected")
	}
}

// Stop and Ask Me, as agreed: at the limit the gate waits for the Operator.
// One More Round lets it run again and, if it still wants changes, the builder
// acts on them before the Operator is asked again. Continue covers the gate for
// the rest of the run.
func TestStopAndAskAsksAtTheLimitAndFollowsTheOperator(t *testing.T) {
	settings := LoopSettings{WhenRoundsRunOut: StopAndAsk, HasExecutionReview: true, MaxExecutionReviewCycles: 2}

	if got := GateAtLimitFor(settings, NodeClassExecutionReview, 1); got != GateRuns {
		t.Fatalf("below the limit: %v", got)
	}
	if got := GateAtLimitFor(settings, NodeClassExecutionReview, 2); got != GateAsks {
		t.Fatalf("at the limit the gate must ask, got %v", got)
	}

	settings.ReviewDecisions = RoundDecisions{ExtraRounds: 1}
	if got := GateAtLimitFor(settings, NodeClassExecutionReview, 2); got != GateRuns {
		t.Fatalf("one more round must run the gate, got %v", got)
	}
	if queued, _ := CanQueueExecutionReviewRework(settings, 3); !queued {
		t.Fatal("a rejection in the extra round must go back to the builder")
	}
	if got := GateAtLimitFor(settings, NodeClassExecutionReview, 3); got != GateAsks {
		t.Fatalf("after the builder acts on the extra round, ask again, got %v", got)
	}

	settings.ReviewDecisions.Continued = true
	if got := GateAtLimitFor(settings, NodeClassExecutionReview, 3); got != GateNotRerun {
		t.Fatalf("continue must settle the gate without asking again, got %v", got)
	}
	if got := GateAtLimitFor(settings, NodeClassValidationGates, 3); got != GateRuns {
		t.Fatalf("a review decision must not touch validation, got %v", got)
	}
}

// A gate Kingdom did not run again records why: its limit, or the Operator's
// Continue. The cause round-trips through the reason code.
func TestNotRerunCauseFollowsTheOperatorsContinue(t *testing.T) {
	settings := LoopSettings{WhenRoundsRunOut: StopAndAsk, HasExecutionReview: true, HasValidationGates: true, MaxExecutionReviewCycles: 1, MaxValidationReworkCycles: 1}
	if got := NotRerunCauseFor(settings, NodeClassExecutionReview); got != LimitReached {
		t.Fatalf("without a decision the cause is the limit, got %q", got)
	}
	settings.ReviewDecisions.Continued = true
	if got := NotRerunCauseFor(settings, NodeClassExecutionReview); got != OperatorContinued {
		t.Fatalf("after Continue the cause is the Operator, got %q", got)
	}
	if got := NotRerunCauseFor(settings, NodeClassValidationGates); got != LimitReached {
		t.Fatalf("a review decision must not change validation's cause, got %q", got)
	}

	codes := map[string]bool{}
	for _, class := range []string{NodeClassExecutionReview, NodeClassValidationGates} {
		for _, cause := range []NotRerunCause{LimitReached, OperatorContinued} {
			code := NotRerunReasonCode(class, cause)
			if code == "" || codes[code] {
				t.Fatalf("%s/%s: reason code %q must be set and unique", class, cause, code)
			}
			codes[code] = true
			if got, ok := NotRerunCauseOfReasonCode(class, code); !ok || got != cause {
				t.Fatalf("%s: %q must read back as %q, got %q ok=%t", class, code, cause, got, ok)
			}
		}
	}
	if got := NotRerunReasonCode(NodeClassExecutionReview, LimitReached); got != "execution_review_cap_auto_succeeded" {
		t.Fatalf("the limit keeps its recorded reason code, got %q", got)
	}
	if _, ok := NotRerunCauseOfReasonCode(NodeClassValidationGates, NotRerunReasonCode(NodeClassExecutionReview, OperatorContinued)); ok {
		t.Fatal("a review code must not read as a validation cause")
	}
	if _, ok := NotRerunCauseOfReasonCode(NodeClassExecutionReview, "llm_invalid_response"); ok {
		t.Fatal("other reason codes have no not-rerun cause")
	}
}
