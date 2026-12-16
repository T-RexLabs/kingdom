package api

import (
	"net/http"
	"strings"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/workflow"
	"kingdom/internal/workspace"
)

func (s *Server) handleGetWorkspaceCapabilities(w http.ResponseWriter, r *http.Request) {
	topology := workspace.ResolveGitProjectTopology(strings.TrimSpace(s.projectRoot), nil)
	response := gen.WorkspaceCapabilities{
		ProjectRoot:          strings.TrimSpace(s.projectRoot),
		DefaultPublishMode:   gen.RunPublishMode(s.defaultPublishMode),
		GitRepo:              topology.IsGitRepo,
		GitWorktreeAvailable: topology.WorktreeAvailable,
	}
	if reason := strings.TrimSpace(topology.FailureReason); reason != "" {
		response.GitWorktreeReason = &reason
	}
	// The default round limits are optional: without a readable bundled
	// workflow the form shows its own placeholder, and the rest still answers.
	if _, definition, err := s.latestWorkflowDefinition(r.Context(), workflow.DefaultWorkflowID); err == nil {
		settings := workflow.ResolveRunLoopSettings(definition, workflow.LoopSettingsOverrides{})
		response.DefaultMaxExecutionReviewCycles = &settings.MaxExecutionReviewCycles
		response.DefaultMaxValidationReworkCycles = &settings.MaxValidationReworkCycles
	}
	writeJSON(w, http.StatusOK, response)
}
