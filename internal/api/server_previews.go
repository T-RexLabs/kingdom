package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/preview"
)

func (s *Server) handleGetRunPreview(w http.ResponseWriter, r *http.Request) {
	runID, ok := s.previewRun(w, r)
	if !ok {
		return
	}
	s.writePreview(w, r, runID, s.previews.Status(runID))
}

func (s *Server) handleStartRunPreview(w http.ResponseWriter, r *http.Request) {
	s.changeRunPreview(w, r, s.previews.Start)
}

func (s *Server) handleStopRunPreview(w http.ResponseWriter, r *http.Request) {
	s.changeRunPreview(w, r, s.previews.Stop)
}

func (s *Server) handleRestartRunPreview(w http.ResponseWriter, r *http.Request) {
	s.changeRunPreview(w, r, s.previews.Restart)
}

func (s *Server) handleReinstallRunPreview(w http.ResponseWriter, r *http.Request) {
	s.changeRunPreview(w, r, s.previews.Reinstall)
}

func (s *Server) changeRunPreview(w http.ResponseWriter, r *http.Request, change func(context.Context, string) (preview.Status, error)) {
	runID, ok := s.previewRun(w, r)
	if !ok {
		return
	}
	status, err := change(r.Context(), runID)
	var cannotStart *preview.StartError
	switch {
	case errors.As(err, &cannotStart):
		writeCanonicalError(w, http.StatusConflict, errorcatalog.CodeDependencyBlocked, cannotStart.Error(), "api.run_preview", map[string]any{"run_id": runID})
	case err != nil:
		s.writeInternalError(w, fmt.Sprintf("change the run's preview: %v", err))
	default:
		s.writePreview(w, r, runID, status)
	}
}

func (s *Server) writePreview(w http.ResponseWriter, r *http.Request, runID string, status preview.Status) {
	result, err := s.runPreview(r.Context(), runID, status)
	if err != nil {
		s.writeInternalError(w, fmt.Sprintf("read the run's preview: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleStreamRunPreviewEvents makes the caller a viewer of the run's
// preview: a status event first and on every change, and an output event
// for each line the server prints.
func (s *Server) handleStreamRunPreviewEvents(w http.ResponseWriter, r *http.Request) {
	runID, ok := s.previewRun(w, r)
	if !ok {
		return
	}
	status, events, unsubscribe, err := s.previews.Subscribe(runID)
	if err != nil {
		s.writeInternalError(w, fmt.Sprintf("follow the run's preview: %v", err))
		return
	}
	defer unsubscribe()
	stream := startEventStream(w)
	writeStatus := func(status preview.Status) bool {
		result, err := s.runPreview(r.Context(), runID, status)
		return err == nil && stream.send("status", result)
	}
	if !writeStatus(status) {
		return
	}
	keepAlive := time.NewTicker(sseKeepAlive)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			if !stream.keepAlive() {
				return
			}
		case event, open := <-events:
			if !open {
				return
			}
			sent := false
			if event.Status != nil {
				sent = writeStatus(*event.Status)
			} else {
				sent = stream.send("output", previewOutputLine{Line: event.Line})
			}
			if !sent {
				return
			}
		}
	}
}

// previewRun is the run the request names, once it exists and Kingdom runs
// previews.
func (s *Server) previewRun(w http.ResponseWriter, r *http.Request) (string, bool) {
	return s.serviceRun(w, r, s.previews != nil, "previews are unavailable", "api.run_preview")
}

// serviceRun is the run the request names, once it exists and Kingdom runs
// the service the endpoint belongs to.
func (s *Server) serviceRun(w http.ResponseWriter, r *http.Request, available bool, unavailable, action string) (string, bool) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if !available {
		writeCanonicalError(w, http.StatusServiceUnavailable, errorcatalog.CodeDependencyBlocked, unavailable, action, nil)
		return "", false
	}
	var exists int
	err := s.db.QueryRowContext(r.Context(), `SELECT 1 FROM workflow_runs WHERE run_id = ?`, runID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", action, map[string]any{"run_id": runID})
		return "", false
	}
	if err != nil {
		s.writeInternalError(w, "fetch run failed")
		return "", false
	}
	return runID, true
}

// previewOutputLine is the data of an output event.
type previewOutputLine struct {
	Line string `json:"line"`
}

// runPreview is the run's preview as the API shows it, with whether the
// run's folder declares one.
func (s *Server) runPreview(ctx context.Context, runID string, status preview.Status) (gen.RunPreview, error) {
	declared, err := s.previews.Declared(ctx, runID)
	if err != nil {
		return gen.RunPreview{}, err
	}
	result := gen.RunPreview{State: gen.RunPreviewState(status.State), Output: status.Output, Declared: declared}
	if result.Output == nil {
		result.Output = []string{}
	}
	if status.URL != "" {
		result.Url = &status.URL
	}
	if status.Reason != "" {
		result.Reason = &status.Reason
	}
	return result, nil
}
