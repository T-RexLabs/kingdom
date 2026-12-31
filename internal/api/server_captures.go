package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"kingdom/internal/agentbrowser"
	gen "kingdom/internal/apigen"
	"kingdom/internal/captures"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/runlook"
)

func (s *Server) handleListRunCaptures(w http.ResponseWriter, r *http.Request) {
	const action = "api.list_run_captures"
	if _, _, ok := s.requirePrincipal(w, r, action); !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if !s.runExists(r.Context(), runID) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", action, map[string]any{"run_id": runID})
		return
	}
	kept, err := s.captures.ForRun(r.Context(), runID)
	if err != nil {
		s.writeInternalError(w, "list run captures failed")
		return
	}
	writeJSON(w, http.StatusOK, captureList(kept))
}

// handleListPlanningSessionCaptures lists the screenshots a planning
// session's planner took of runs' pages.
func (s *Server) handleListPlanningSessionCaptures(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := s.planningSessionOf(w, r, "api.list_planning_session_captures")
	if !ok {
		return
	}
	kept, err := s.captures.ForPlanningSession(r.Context(), sessionID)
	if err != nil {
		s.writeInternalError(w, "list planning session captures failed")
		return
	}
	writeJSON(w, http.StatusOK, captureList(kept))
}

// handleListPlanningSessionRuns lists the runs a planning session's planner
// opened a page of.
func (s *Server) handleListPlanningSessionRuns(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := s.planningSessionOf(w, r, "api.list_planning_session_runs")
	if !ok {
		return
	}
	views, err := runlook.Views(r.Context(), s.db, sessionID)
	if err != nil {
		s.writeInternalError(w, "list planning session runs failed")
		return
	}
	list := gen.PlanningRunViewList{Runs: make([]gen.PlanningRunView, len(views))}
	for i, view := range views {
		run := gen.PlanningRunView{RunId: view.RunID, WorkOrderTitle: view.Title, LastViewedAt: mustParseRFC3339(view.LastViewedAt)}
		if s.previews != nil {
			if run.LiveApp, err = s.previews.Declared(r.Context(), view.RunID); err != nil {
				s.writeInternalError(w, "read the run's Live App failed")
				return
			}
		}
		if run.PlannerPage, err = s.plannerPage(r.Context(), sessionID, view.RunID); err != nil {
			s.writeInternalError(w, "read the planner's page failed")
			return
		}
		list.Runs[i] = run
	}
	writeJSON(w, http.StatusOK, list)
}

// plannerPage is the page the session's planner has open in the run's
// browser, while its turn is at work and has one there; a page of a turn
// that ended closes at the next sweep.
func (s *Server) plannerPage(ctx context.Context, sessionID, runID string) (*gen.AgentPage, error) {
	if s.browsers == nil {
		return nil, nil
	}
	for _, page := range s.browsers.Status(runID).Pages {
		if page.Owner.Kind != agentbrowser.OwnerPlanner {
			continue
		}
		owner, err := s.findPageOwner(ctx, page.Owner)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if owner.planningSession == sessionID && owner.atWork {
			found := agentPage(owner, page.Page)
			return &found, nil
		}
	}
	return nil, nil
}

func captureList(kept []captures.Capture) gen.CaptureListResponse {
	list := gen.CaptureListResponse{Captures: make([]gen.Capture, len(kept))}
	for i, capture := range kept {
		list.Captures[i] = gen.Capture{
			Id: capture.ID, RunId: capture.RunID, AttemptId: optional(capture.Taker.AttemptID), PlanningSessionId: optional(capture.Taker.PlanningSessionID),
			MessageId: capture.MessageID, CallId: capture.CallID, Address: capture.Address, Title: capture.Title,
			Width: capture.Width, Height: capture.Height, Sha256: capture.SHA256, SizeBytes: capture.SizeBytes,
			Url: "/runs/" + capture.RunID + "/captures/" + capture.ID, CreatedAt: mustParseRFC3339(capture.CreatedAt),
		}
	}
	return list
}

// optional is a field that is absent when empty.
func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// handleGetRunCapture serves a screenshot to the run it belongs to. It never
// changes, so the browser keeps it.
func (s *Server) handleGetRunCapture(w http.ResponseWriter, r *http.Request) {
	const action = "api.get_run_capture"
	if _, _, ok := s.requirePrincipal(w, r, action); !ok {
		return
	}
	runID, captureID := strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("capture_id"))
	capture, image, err := s.captures.Image(r.Context(), captureID)
	if err == nil && capture.RunID != runID {
		err = captures.ErrNotFound
	}
	if errors.Is(err, captures.ErrNotFound) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "screenshot not found", action, map[string]any{"run_id": runID, "capture_id": captureID})
		return
	}
	if err != nil {
		s.writeInternalError(w, "read run capture failed")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(image)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}
