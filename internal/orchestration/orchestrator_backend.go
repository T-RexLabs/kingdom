package orchestration

import (
	"context"
	"fmt"

	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
)

func (o *orchestrationLoop) workflowExecutor(run runSnapshot, node nodeDefinition) (provider.Provider, error) {
	switch run.BackendEngine {
	case "rexy":
		if o.rexyWorkflow == nil {
			return nil, fmt.Errorf("Rexy workflow execution is not configured")
		}
		return o.rexyWorkflow, nil
	case "", "opencode":
		if usesRexyAdvisor(run, node) {
			if err := o.checkRexyAdvisor(run, executionSpecForNode(node.NodeID, node.NodeClass)); err != nil {
				return nil, err
			}
			return o.rexyAdvisor, nil
		}
		if o.provider == nil {
			return nil, fmt.Errorf("OpenCode workflow execution is not configured")
		}
		return o.provider, nil
	default:
		return nil, fmt.Errorf("unknown persisted workflow backend %q", run.BackendEngine)
	}
}

// attemptExecutor routes lifecycle operations by durable ownership, not the
// configured default. A missing executor does not prove a request stopped.
func (o *orchestrationLoop) attemptExecutor(ctx context.Context, attemptID string) (executor provider.Provider, rexyOwned bool, err error) {
	engine, instance, err := o.executionStore.AttemptBackend(ctx, attemptID)
	if err != nil {
		return nil, false, err
	}
	switch engine {
	case "rexy":
		return o.rexyWorkflow, true, nil
	case "", "opencode":
		if instance == rexy.AdvisorInstanceID {
			return o.rexyAdvisor, true, nil
		}
		return o.provider, false, nil
	default:
		return nil, false, fmt.Errorf("unknown persisted workflow backend %q", engine)
	}
}

func (o *orchestrationLoop) cancelInflightProviderAttempt(ctx context.Context, attemptID string) error {
	executor, _, err := o.attemptExecutor(ctx, attemptID)
	if err != nil {
		return err
	}
	if executor == nil {
		return fmt.Errorf("execution provider is not configured")
	}
	return executor.Cancel(ctx, attemptID)
}
