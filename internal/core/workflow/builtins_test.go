package workflow

import (
	"reflect"
	"sort"
	"testing"
)

func gatedWorkOrder() Definition {
	return Definition{
		Version:    "v1",
		WorkflowID: "work-order-v1",
		Name:       "Work Order",
		Nodes: []Node{
			{NodeID: "implementation", RequiredRole: "builder", NodeClass: NodeClassDelegatedExecution},
			{NodeID: "execution_review", RequiredRole: "reviewer", NodeClass: NodeClassExecutionReview},
			{NodeID: "quality_validation", RequiredRole: "qa-validator", NodeClass: NodeClassValidationGates},
			{NodeID: "security_validation", RequiredRole: "security-validator", NodeClass: NodeClassValidationGates},
			{NodeID: "open_items", RequiredRole: "coordinator", NodeClass: NodeClassOpenItems},
			{NodeID: "completion", RequiredRole: "governance", NodeClass: "completion"},
		},
		Edges: []Edge{
			{From: "implementation", To: "execution_review", On: "success"},
			{From: "execution_review", To: "quality_validation", On: "success"},
			{From: "execution_review", To: "security_validation", On: "success"},
			{From: "quality_validation", To: "open_items", On: "success"},
			{From: "security_validation", To: "open_items", On: "success"},
			{From: "open_items", To: "completion", On: "success"},
		},
		Metadata: Metadata{MaxExecutionReviewCycles: refInt(5), MaxValidationReworkCycles: refInt(5)},
	}
}

func edgeStrings(edges []Edge) []string {
	out := make([]string, 0, len(edges))
	for _, edge := range edges {
		out = append(out, edge.From+">"+edge.To+":"+edge.On)
	}
	sort.Strings(out)
	return out
}

func TestGateVariantsJoinTheNeighboursOfEachRemovedGate(t *testing.T) {
	variants := GateVariants(gatedWorkOrder())
	want := map[string][]string{
		"work-order-without-review-v1": {
			"implementation>quality_validation:success",
			"implementation>security_validation:success",
			"open_items>completion:success",
			"quality_validation>open_items:success",
			"security_validation>open_items:success",
		},
		"work-order-without-validation-v1": {
			"execution_review>open_items:success",
			"implementation>execution_review:success",
			"open_items>completion:success",
		},
		"work-order-without-review-validation-v1": {
			"implementation>open_items:success",
			"open_items>completion:success",
		},
	}
	if len(variants) != len(want) {
		t.Fatalf("got %d variants, want %d", len(variants), len(want))
	}
	for _, variant := range variants {
		wantEdges, ok := want[variant.WorkflowID]
		if !ok {
			t.Fatalf("unexpected variant %q", variant.WorkflowID)
		}
		if got := edgeStrings(variant.Edges); !reflect.DeepEqual(got, wantEdges) {
			t.Errorf("%s edges = %v, want %v", variant.WorkflowID, got, wantEdges)
		}
		if _, err := NewParser(nil).ParseDefinition(variant); err != nil {
			t.Errorf("%s does not parse: %v", variant.WorkflowID, err)
		}
	}
}

func TestGateVariantsDropTheLimitOfARemovedGate(t *testing.T) {
	for _, variant := range GateVariants(gatedWorkOrder()) {
		hasReview := definitionHasNodeClass(variant.Nodes, NodeClassExecutionReview)
		hasValidation := definitionHasNodeClass(variant.Nodes, NodeClassValidationGates)
		if (variant.Metadata.MaxExecutionReviewCycles != nil) != hasReview || (variant.Metadata.MaxValidationReworkCycles != nil) != hasValidation {
			t.Errorf("%s keeps the limit of a removed gate: %+v", variant.WorkflowID, variant.Metadata)
		}
	}
	if got := GateVariants(gatedWorkOrder())[0].Name; got != "Work Order Without Review" {
		t.Errorf("name = %q", got)
	}
}

func TestBuiltInWorkflowIDNamesTheVariantForTheChosenGates(t *testing.T) {
	cases := map[[2]bool]string{
		{true, true}:   "work-order-v1",
		{false, true}:  "work-order-without-review-v1",
		{true, false}:  "work-order-without-validation-v1",
		{false, false}: "work-order-without-review-validation-v1",
	}
	for gates, want := range cases {
		if got := BuiltInWorkflowID(gates[0], gates[1]); got != want {
			t.Errorf("BuiltInWorkflowID(%v, %v) = %q, want %q", gates[0], gates[1], got, want)
		}
	}
}

// Without a review step, validation rework still goes back to the builder and
// both validators count as one round.
func TestValidationLoopScopeWithoutReviewReplaysFromTheBuilder(t *testing.T) {
	variant := GateVariants(gatedWorkOrder())[0]
	graph, err := NewParser(nil).ParseDefinition(variant)
	if err != nil {
		t.Fatal(err)
	}
	plan, ok, err := ResolveExecutionLoopScopePlan(graph, "quality_validation")
	if err != nil || !ok {
		t.Fatalf("resolve: ok=%t err=%v", ok, err)
	}
	if !reflect.DeepEqual(plan.ParticipantNodeIDs, []string{"quality_validation", "security_validation"}) {
		t.Fatalf("participants = %v", plan.ParticipantNodeIDs)
	}
	if !reflect.DeepEqual(plan.ReplayAnchorNodeIDs, []string{"implementation"}) {
		t.Fatalf("replay anchors = %v, want the builder", plan.ReplayAnchorNodeIDs)
	}
}
