package orchestration

import (
	"context"
	"fmt"

	"kingdom/internal/core/workflow"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/providers/rexy"
)

func usesRexyAdvisor(run runSnapshot, node nodeDefinition) bool {
	return run.RexyAdvisorModel != "" && node.RequiredRole == "architecture-advisor" &&
		workflow.ResolveNodeClass(node.NodeID, node.NodeClass) == workflow.NodeClassAdvisorConsultation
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

func (o *orchestrationLoop) attemptUsesRexyAdvisor(ctx context.Context, attemptID string) (bool, error) {
	instance, err := o.executionStore.ActiveAttemptProviderInstance(ctx, attemptID)
	return instance == rexy.AdvisorInstanceID, err
}
