package executionoutput

import (
	"encoding/json"
	"reflect"
	"testing"

	"kingdom/internal/core/workflow"
)

func structuredOpenItems(t *testing.T, nodeID, nodeClass, text, claimed string) any {
	t.Helper()
	result, err := Validate(nodeID, nodeClass, text, claimed)
	if err != nil {
		t.Fatalf("%s: %v", nodeClass, err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(result.StructuredPayloadJSON), &payload); err != nil {
		t.Fatal(err)
	}
	return payload["open_items"]
}

func TestSettlementReadsRaisedOpenItems(t *testing.T) {
	section := "\n\n## Open Items\n- The studio director must approve the limits.\n"
	for _, tc := range []struct{ nodeID, class, text string }{
		{"plan_drafting", workflow.NodeClassPlanDrafting, "## Plan\n- Draft it." + section},
		{"quality_validation", workflow.NodeClassValidationGates, "VERDICT: PASS\n\nChecks passed." + section},
	} {
		got := structuredOpenItems(t, tc.nodeID, tc.class, tc.text, `{"open_items":["claimed by the provider"]}`)
		want := []any{"The studio director must approve the limits."}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s stored %#v; want %#v", tc.class, got, want)
		}
	}
}

func TestSettlementStoresNoOpenItemsForOtherClassesOrWithoutASection(t *testing.T) {
	section := "\n\n## Open Items\n- Approve it.\n"
	if got := structuredOpenItems(t, "implementation", workflow.NodeClassDelegatedExecution, "Done."+section, `{"open_items":["claimed"]}`); got != nil {
		t.Errorf("builder answer stored %#v", got)
	}
	if got := structuredOpenItems(t, "execution_review", workflow.NodeClassExecutionReview, "VERDICT: PASS\n\nFine."+section, ""); got != nil {
		t.Errorf("review answer stored %#v; the review sets Open Items aside without raising them", got)
	}
	if got := structuredOpenItems(t, "plan_drafting", workflow.NodeClassPlanDrafting, "## Plan\n- Draft it.", ""); got != nil {
		t.Errorf("plan without a section stored %#v", got)
	}
}

func TestSettlementReadsTheOpenItemsSummary(t *testing.T) {
	text := "## Open Items\n- Approve lodging $200 per night. [plan_drafting-1, quality_validation-1]\n"
	got := structuredOpenItems(t, "open_items", workflow.NodeClassOpenItems, text, "")
	want := []any{map[string]any{"text": "Approve lodging $200 per night.", "covers": []any{"plan_drafting-1", "quality_validation-1"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("summary stored %#v; want %#v", got, want)
	}
}
