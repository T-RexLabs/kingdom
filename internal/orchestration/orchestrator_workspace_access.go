package orchestration

import (
	"fmt"
	"path/filepath"
	"slices"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/workspacepaths"
	"kingdom/internal/providers/provider"
)

func preparedWorkflowAccess(req provider.ExecuteRequest, node nodeDefinition, spec nodeExecutionSpec, prepared preparedNodeWorkspace) (*provider.WorkspaceAccess, error) {
	if req.Agent != node.RequiredRole || req.WorkspacePath != prepared.WorkspacePath || !filepath.IsAbs(prepared.ProjectRootBoundary) {
		return nil, fmt.Errorf("workflow request does not match the prepared workspace and role")
	}
	boundary, err := filepath.EvalSymlinks(prepared.ProjectRootBoundary)
	if err != nil {
		return nil, fmt.Errorf("resolve prepared project boundary: %w", err)
	}
	root, err := filepath.EvalSymlinks(prepared.WorkspacePath)
	if err != nil {
		return nil, fmt.Errorf("resolve prepared workflow workspace: %w", err)
	}
	if !workspacepaths.Within(boundary, root) {
		return nil, fmt.Errorf("prepared workflow workspace is outside its project boundary")
	}
	class := workflow.ResolveNodeClass(node.NodeID, node.NodeClass)
	tools := provider.WorkspaceTools(node.RequiredRole)
	switch spec.WorkspaceKind {
	case workspaceCanonical:
		if class != workflow.NodeClassDelegatedExecution || spec.ArtifactPersistence != nodeArtifactPersistenceWorkspace || prepared.CleanupMarkedAt != "" {
			return nil, fmt.Errorf("canonical workflow workspace requires an implementation artifact contract")
		}
	case workspacePrivateSource, workspacePrivateSnapshot:
		if spec.ArtifactPersistence != nodeArtifactPersistenceDirect || prepared.CleanupMarkedAt == "" {
			return nil, fmt.Errorf("private workflow workspace requires direct artifact persistence and a cleanup marker")
		}
		tools = slices.DeleteFunc(tools, func(tool string) bool {
			return tool == "edit" || (tool == "shell" && class != workflow.NodeClassValidationGates)
		})
	default:
		return nil, fmt.Errorf("workflow request has no prepared provider workspace")
	}
	return provider.NewWorkspaceAccess(req, class, tools)
}
