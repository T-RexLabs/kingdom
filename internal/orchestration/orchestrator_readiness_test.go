package orchestration

import (
	"context"
	"testing"
)

// Readiness follows each node's stored class, not its ID, so custom node IDs
// keep their class's blocking rules.
func TestIsNodeReadyUsesStoredClassForArbitraryNodeID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		planState string
		nodes     []nodeDefinition
		status    map[string]string
		edges     []edgeDefinition
	}{
		{
			name:      "plan decision waits while the decision is pending",
			planState: "awaiting_plan_decision",
			nodes:     []nodeDefinition{{NodeID: "approval_gate", RequiredRole: "governance", NodeClass: "plan_decision"}},
			status:    map[string]string{"approval_gate": "pending"},
		},
		{
			name:      "execution kickoff waits while a plan node is pending",
			planState: "approved",
			nodes: []nodeDefinition{
				{NodeID: "approval_gate", RequiredRole: "governance", NodeClass: "plan_decision"},
				{NodeID: "council_plan", RequiredRole: "plan-author", NodeClass: "plan_drafting"},
				{NodeID: "kickoff", RequiredRole: "plan-author", NodeClass: "execution_kickoff"},
			},
			status: map[string]string{"approval_gate": "succeeded", "council_plan": "pending", "kickoff": "pending"},
			edges:  []edgeDefinition{{FromNodeID: "approval_gate", ToNodeID: "kickoff", On: "success"}},
		},
		{
			name:      "completion waits for every validation gate",
			planState: "approved",
			nodes: []nodeDefinition{
				{NodeID: "review_gate", RequiredRole: "reviewer", NodeClass: "execution_review"},
				{NodeID: "quality_gate", RequiredRole: "qa-validator", NodeClass: "validation_gates"},
				{NodeID: "final_seal", RequiredRole: "governance", NodeClass: "completion"},
			},
			status: map[string]string{"review_gate": "succeeded", "quality_gate": "pending", "final_seal": "pending"},
			edges:  []edgeDefinition{{FromNodeID: "review_gate", ToNodeID: "final_seal", On: "success"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			latest := make(map[string]nodeAttempt, len(tt.status))
			for nodeID, status := range tt.status {
				latest[nodeID] = nodeAttempt{NodeID: nodeID, Attempt: 1, NodeStatus: status}
			}
			loop := orchestrationLoop{}
			target := tt.nodes[len(tt.nodes)-1]
			ready, err := loop.isNodeReady(context.Background(), runSnapshot{RunID: "run_custom_class", PlanState: tt.planState}, target, buildResolvedNodeClassIndex(tt.nodes), latest, tt.edges)
			if err != nil {
				t.Fatalf("readiness: %v", err)
			}
			if ready {
				t.Fatalf("expected %s node %q to stay blocked", target.NodeClass, target.NodeID)
			}
		})
	}
}
