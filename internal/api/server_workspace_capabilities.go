package api

import (
	"database/sql"
	"errors"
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
	_, definition, err := s.latestWorkflowDefinition(r.Context(), workflow.DefaultWorkflowID)
	switch {
	case err == nil:
		settings := workflow.ResolveRunLoopSettings(definition, workflow.LoopSettingsOverrides{})
		response.DefaultMaxExecutionReviewCycles = &settings.MaxExecutionReviewCycles
		response.DefaultMaxValidationReworkCycles = &settings.MaxValidationReworkCycles
	case !errors.Is(err, sql.ErrNoRows):
		s.writeInternalError(w, "read workflow defaults failed")
		return
	}
	writeJSON(w, http.StatusOK, response)
}
