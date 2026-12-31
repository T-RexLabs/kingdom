package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	gen "kingdom/internal/apigen"
	"kingdom/internal/captures"
	"kingdom/internal/core/errorcatalog"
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
	list := gen.CaptureListResponse{Captures: make([]gen.Capture, len(kept))}
	for i, capture := range kept {
		list.Captures[i] = gen.Capture{
			Id: capture.ID, AttemptId: capture.AttemptID, MessageId: capture.MessageID, CallId: capture.CallID, Address: capture.Address, Title: capture.Title,
			Width: capture.Width, Height: capture.Height, Sha256: capture.SHA256, SizeBytes: capture.SizeBytes,
			Url: "/runs/" + runID + "/captures/" + capture.ID, CreatedAt: mustParseRFC3339(capture.CreatedAt),
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// handleGetRunCapture serves a screenshot to the run it belongs to. It never
// changes, so the browser keeps it.
func (s *Server) handleGetRunCapture(w http.ResponseWriter, r *http.Request) {
	const action = "api.get_run_capture"
	if _, _, ok := s.requirePrincipal(w, r, action); !ok {
		return
	}
	runID, captureID := strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("capture_id"))
	_, image, err := s.captures.Image(r.Context(), runID, captureID)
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
