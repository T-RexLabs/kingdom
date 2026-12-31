package api

import (
	"context"
	"database/sql"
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
	if status.Fix != "" {
		result.Fix = &status.Fix
	}
	roles, err := s.attemptRoles(r.Context(), runID)
	if err != nil {
		s.writeInternalError(w, "read the agents' roles failed")
		return
	}
	for i, page := range status.Pages {
		result.Pages[i] = agentPage(page.AttemptID, roles[page.AttemptID], page.Page)
	}
	// A stable order, so the pane's list of browsers does not reshuffle.
	slices.SortFunc(result.Pages, func(a, b gen.AgentPage) int { return strings.Compare(a.AttemptId, b.AttemptId) })
	writeJSON(w, http.StatusOK, result)
}

// attemptRoles are the roles of the run's attempts' agents, by attempt.
func (s *Server) attemptRoles(ctx context.Context, runID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.attempt_id, n.required_role FROM attempt_executions a JOIN node_runs n ON n.node_run_id = a.node_run_id WHERE a.run_id = ?`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := map[string]string{}
	for rows.Next() {
		var attemptID, role string
		if err := rows.Scan(&attemptID, &role); err != nil {
			return nil, err
		}
		roles[attemptID] = role
	}
	return roles, rows.Err()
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
	stream := startEventStream(w)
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
		case <-viewer.Changes():
			frame, page, closed := viewer.Take()
			if page != nil && !stream.send("page", agentPage(attemptID, role, *page)) {
				return
			}
			if frame != nil && !stream.send("frame", agentFrame{Data: frame.JPEG, Width: frame.Width, Height: frame.Height}) {
				return
			}
			if closed {
				stream.send("closed", struct{}{})
				return
			}
		}
	}
}

// browserRun is the run the request names, once it exists and Kingdom runs
// agents' browsers.
func (s *Server) browserRun(w http.ResponseWriter, r *http.Request) (string, bool) {
	return s.serviceRun(w, r, s.browsers != nil, "agents' browsers are unavailable", "api.run_browser")
}
