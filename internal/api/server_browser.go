package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"kingdom/internal/agentbrowser"
	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
)

func (s *Server) handleGetRunBrowser(w http.ResponseWriter, r *http.Request) {
	runID, ok := s.browserRun(w, r)
	if !ok {
		return
	}
	status := s.browsers.Status(runID)
	result := gen.RunBrowser{Install: gen.RunBrowserInstall(status.Install), Pages: make([]gen.AgentPage, len(status.Pages))}
	if status.Problem != "" {
		result.Problem = &status.Problem
	}
	for i, page := range status.Pages {
		role, err := s.attemptRole(r.Context(), page.AttemptID)
		if err != nil {
			s.writeInternalError(w, "read the agent's role failed")
			return
		}
		result.Pages[i] = agentPage(page.AttemptID, role, page.Page)
	}
	// A stable order, so the pane's list of browsers does not reshuffle.
	slices.SortFunc(result.Pages, func(a, b gen.AgentPage) int { return strings.Compare(a.AttemptId, b.AttemptId) })
	writeJSON(w, http.StatusOK, result)
}

// attemptRole is the role of the run attempt's agent.
func (s *Server) attemptRole(ctx context.Context, attemptID string) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx, `SELECT n.required_role FROM attempt_executions a JOIN node_runs n ON n.node_run_id = a.node_run_id WHERE a.attempt_id = ?`, attemptID).Scan(&role)
	return role, err
}

func agentPage(attemptID, role string, page agentbrowser.PageView) gen.AgentPage {
	return gen.AgentPage{AttemptId: attemptID, Role: role, Address: page.Address, Title: page.Title, Width: page.Width, Height: page.Height}
}

// agentFrame is the data of a frame event: a JPEG of what the agent's page
// shows.
type agentFrame struct {
	Data   string `json:"data"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// handleStreamRunAgentView makes the caller a watcher of one agent's page:
// its page first and on every change, frames of what it shows, and a closed
// event once the agent's attempt ends.
func (s *Server) handleStreamRunAgentView(w http.ResponseWriter, r *http.Request) {
	runID, ok := s.browserRun(w, r)
	if !ok {
		return
	}
	attemptID := strings.TrimSpace(r.PathValue("attempt_id"))
	role, err := s.attemptRole(r.Context(), attemptID)
	if errors.Is(err, sql.ErrNoRows) {
		err = agentbrowser.ErrNotOpen
	}
	var viewer *agentbrowser.Viewer
	if err == nil {
		viewer, err = s.browsers.Watch(runID, attemptID)
	}
	if errors.Is(err, agentbrowser.ErrNotOpen) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, err.Error(), "api.run_agent_view", map[string]any{"run_id": runID, "attempt_id": attemptID})
		return
	}
	if err != nil {
		s.writeInternalError(w, fmt.Sprintf("watch the agent's page: %v", err))
		return
	}
	defer viewer.Close()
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
		case <-viewer.Changes():
			frame, page, closed := viewer.Take()
			if page != nil && !write("page", agentPage(attemptID, role, *page)) {
				return
			}
			if frame != nil && !write("frame", agentFrame{Data: base64.StdEncoding.EncodeToString(frame.JPEG), Width: frame.Width, Height: frame.Height}) {
				return
			}
			if closed {
				write("closed", struct{}{})
				return
			}
		}
	}
}

// browserRun is the run the request names, once it exists and Kingdom runs
// agents' browsers.
func (s *Server) browserRun(w http.ResponseWriter, r *http.Request) (string, bool) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if s.browsers == nil {
		writeCanonicalError(w, http.StatusServiceUnavailable, errorcatalog.CodeDependencyBlocked, "agents' browsers are unavailable", "api.run_browser", nil)
		return "", false
	}
	var exists int
	err := s.db.QueryRowContext(r.Context(), `SELECT 1 FROM workflow_runs WHERE run_id = ?`, runID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", "api.run_browser", map[string]any{"run_id": runID})
		return "", false
	}
	if err != nil {
		s.writeInternalError(w, "fetch run failed")
		return "", false
	}
	return runID, true
}
