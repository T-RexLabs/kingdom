package orchestration

import (
	"fmt"

	"kingdom/internal/core/workflow"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/providers/rexy"
)

func usesRexyAdvisor(run runSnapshot, node nodeDefinition) bool {
	if run.BackendEngine != "" && run.BackendEngine != "opencode" {
		return false
	}
	if run.RexyAdvisorModel == "" || workflow.ResolveNodeClass(node.NodeID, node.NodeClass) != workflow.NodeClassAdvisorConsultation {
		return false
	}
	return rexy.SupportsConsultationRole(node.RequiredRole) &&
		(node.RequiredRole == "architecture-advisor" || run.RexyAllBundledConsultations)
}

func (o *orchestrationLoop) checkRexyAdvisor(run runSnapshot, spec nodeExecutionSpec) error {
	if spec.Mode != executionstore.ExecutionModeProviderBacked || spec.CompletionMode != executionstore.ProviderCompletionModeServerResponse ||
		spec.WorkspaceKind != workspacePrivateSource || spec.ArtifactPersistence != nodeArtifactPersistenceDirect {
		return fmt.Errorf("Rexy advisor requires a response-only consultation")
	}
	if o.rexyAdvisor == nil || o.rexyAdvisorModel != run.RexyAdvisorModel {
		return fmt.Errorf("the Rexy advisor model pinned to this run is not configured")
	}
	return nil
}
