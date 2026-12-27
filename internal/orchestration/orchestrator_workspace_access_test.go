package orchestration

import (
	"errors"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/providers/provider"
)

func TestPreparedWorkflowAccessFollowsArtifactContract(t *testing.T) {
	for _, scenario := range []struct {
		role, class          string
		private, edit, shell bool
	}{
		{role: "builder", class: workflow.NodeClassDelegatedExecution, edit: true, shell: true},
		{role: "qa-validator", class: workflow.NodeClassValidationGates, private: true, shell: true},
		{role: "architecture-advisor", class: workflow.NodeClassAdvisorConsultation, private: true},
	} {
		t.Run(scenario.role, func(t *testing.T) {
			root := t.TempDir()
			prepared := preparedNodeWorkspace{WorkspacePath: root, ProjectRootBoundary: root}
			if scenario.private {
				prepared.CleanupMarkedAt = "fixture-cleanup"
			}
			node := nodeDefinition{NodeID: "fixture", NodeClass: scenario.class, RequiredRole: scenario.role}
			req := provider.ExecuteRequest{AttemptID: "attempt", InvocationID: "invocation", Agent: scenario.role, WorkspacePath: root}
			access, err := preparedWorkflowAccess(req, node, executionSpecForNode(node.NodeID, node.NodeClass), prepared)
			if err != nil {
				t.Fatal(err)
			}
			if !access.AllowsTool("read") || access.AllowsTool("edit") != scenario.edit || access.AllowsTool("shell") != scenario.shell {
				t.Fatal("tool set does not match the workspace and artifact contract")
			}
			if err := access.AuthorizePath("read", "nested/Kingdom-Artifacts/run/summary.md"); !errors.Is(err, provider.ErrWorkspacePathDenied) {
				t.Fatalf("read of protected artifact mirror: %v", err)
			}
		})
	}
}

func TestPreparedWorkflowAccessRejectsMismatchedBinding(t *testing.T) {
	for _, mismatch := range []string{"role", "path", "boundary", "cleanup"} {
		t.Run(mismatch, func(t *testing.T) {
			root := t.TempDir()
			node := nodeDefinition{NodeID: "fixture", NodeClass: workflow.NodeClassAdvisorConsultation, RequiredRole: "architecture-advisor"}
			req := provider.ExecuteRequest{AttemptID: "attempt", InvocationID: "invocation", Agent: node.RequiredRole, WorkspacePath: root}
			prepared := preparedNodeWorkspace{WorkspacePath: root, ProjectRootBoundary: root, CleanupMarkedAt: "fixture-cleanup"}
			switch mismatch {
			case "role":
				req.Agent = "builder"
			case "path":
				req.WorkspacePath = t.TempDir()
			case "boundary":
				prepared.ProjectRootBoundary = t.TempDir()
			case "cleanup":
				prepared.CleanupMarkedAt = ""
			}
			if _, err := preparedWorkflowAccess(req, node, executionSpecForNode(node.NodeID, node.NodeClass), prepared); err == nil {
				t.Fatal("mismatched workspace acquired tool access")
			}
		})
	}
}
