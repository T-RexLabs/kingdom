package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/preview"
)

// previewKeepAlive keeps an idle preview stream open through proxies.
const previewKeepAlive = 15 * time.Second

func (s *Server) handleGetRunPreview(w http.ResponseWriter, r *http.Request) {
	runID, ok := s.previewRun(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, runPreview(s.previews.Status(runID)))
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
		writeJSON(w, http.StatusOK, runPreview(status))
	}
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
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	write := func(event string, payload any) bool {
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !write("status", runPreview(status)) {
		return
	}
	keepAlive := time.NewTicker(previewKeepAlive)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case event, open := <-events:
			if !open {
				return
			}
			sent := false
			if event.Status != nil {
				sent = write("status", runPreview(*event.Status))
			} else {
				sent = write("output", previewOutputLine{Line: event.Line})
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
	runID := strings.TrimSpace(r.PathValue("id"))
	if s.previews == nil {
		writeCanonicalError(w, http.StatusServiceUnavailable, errorcatalog.CodeDependencyBlocked, "previews are unavailable", "api.run_preview", nil)
		return "", false
	}
	var exists int
	err := s.db.QueryRowContext(r.Context(), `SELECT 1 FROM workflow_runs WHERE run_id = ?`, runID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", "api.run_preview", map[string]any{"run_id": runID})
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

func runPreview(status preview.Status) gen.RunPreview {
	result := gen.RunPreview{State: gen.RunPreviewState(status.State), Output: status.Output}
	if result.Output == nil {
		result.Output = []string{}
	}
	if status.URL != "" {
		result.Url = &status.URL
	}
	if status.Reason != "" {
		result.Reason = &status.Reason
	}
	return result
}
