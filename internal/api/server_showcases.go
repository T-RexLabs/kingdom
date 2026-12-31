package api

import (
	"net/http"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/showcase"
)

func (s *Server) handleListRunShowcases(w http.ResponseWriter, r *http.Request) {
	const action = "api.list_run_showcases"
	if _, _, ok := s.requirePrincipal(w, r, action); !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if !s.runExists(r.Context(), runID) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", action, map[string]any{"run_id": runID})
		return
	}
	showcases, err := s.showcases.ForRun(r.Context(), runID)
	if err != nil {
		s.writeInternalError(w, "list run showcases failed")
		return
	}
	writeJSON(w, http.StatusOK, s.showcaseList(showcases))
}

func (s *Server) handleListPlanningSessionShowcases(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := s.planningSessionOf(w, r, "api.list_planning_session_showcases")
	if !ok {
		return
	}
	showcases, err := s.showcases.ForPlanningSession(r.Context(), sessionID)
	if err != nil {
		s.writeInternalError(w, "list planning session showcases failed")
		return
	}
	writeJSON(w, http.StatusOK, s.showcaseList(showcases))
}

// planningSessionOf is the planning session the request names, once the
// caller may see it and it exists.
func (s *Server) planningSessionOf(w http.ResponseWriter, r *http.Request, action string) (string, bool) {
	if _, _, ok := s.requirePrincipal(w, r, action); !ok {
		return "", false
	}
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" {
		s.writeBadRequest(w, "planning session id is required")
		return "", false
	}
	if _, found, err := s.planningStore.GetSession(r.Context(), sessionID); err != nil {
		s.writeInternalError(w, "fetch planning session failed")
		return "", false
	} else if !found {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "planning session not found", action, map[string]any{"planning_session_id": sessionID})
		return "", false
	}
	return sessionID, true
}

// showcaseList presents showcases with the content listener's address of each
// version.
func (s *Server) showcaseList(showcases []showcase.Showcase) gen.ShowcaseListResponse {
	list := gen.ShowcaseListResponse{Showcases: make([]gen.Showcase, len(showcases))}
	for i, item := range showcases {
		presented := gen.Showcase{Id: item.ID, Title: item.Title, CreatedAt: mustParseRFC3339(item.CreatedAt), Versions: make([]gen.ShowcaseVersion, len(item.Versions))}
		for j, version := range item.Versions {
			presented.Versions[j] = gen.ShowcaseVersion{
				Version:     version.Number,
				Url:         s.showcaseOrigin + showcase.ContentPath(version.ShowcaseID, version.SHA256),
				Sha256:      version.SHA256,
				SizeBytes:   version.SizeBytes,
				Role:        absentIfEmpty(version.Role),
				AttemptId:   absentIfEmpty(version.AttemptID),
				SourceRunId: sourceRunID(version.SourceRunID),
				MessageId:   version.MessageID,
				CallId:      version.CallID,
				CreatedAt:   mustParseRFC3339(version.CreatedAt),
			}
			if version.FromPlanning {
				presented.Versions[j].FromPlanning = &version.FromPlanning
			}
		}
		list.Showcases[i] = presented
	}
	return list
}

// absentIfEmpty leaves an empty value out of the response.
func absentIfEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// sourceRunID presents a planning version's turn; a run's version has none.
func sourceRunID(value string) *openapi_types.UUID {
	if value == "" {
		return nil
	}
	id := openapi_types.UUID(mustParseOpenAPIUUID(value))
	return &id
}
