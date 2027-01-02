package api

import (
	"cmp"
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
	result := gen.RunBrowser{Install: gen.RunBrowserInstall(status.Install), Pages: make([]gen.AgentPage, 0, len(status.Pages))}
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
	for _, page := range status.Pages {
		owner := pageOwner{Owner: page.Owner, role: roles[page.Owner.ID]}
		if page.Owner.Kind == agentbrowser.OwnerPlanner {
			owner, err = s.findPageOwner(r.Context(), page.Owner)
			// A planner turn that ended, or whose session was deleted, is
			// gone; its page closes at the next sweep.
			if errors.Is(err, sql.ErrNoRows) || (err == nil && !owner.atWork) {
				continue
			}
			if err != nil {
				s.writeInternalError(w, "read the planner's chat failed")
				return
			}
		}
		result.Pages = append(result.Pages, agentPage(owner, page.Page))
	}
	// A stable order, so the pane's list of browsers does not reshuffle.
	slices.SortFunc(result.Pages, func(a, b gen.AgentPage) int {
		return cmp.Or(strings.Compare(string(a.OwnerKind), string(b.OwnerKind)), strings.Compare(a.OwnerId, b.OwnerId))
	})
	writeJSON(w, http.StatusOK, result)
}

// pageOwner is whose a page is, as people are told: the agent's role, or the
// planner and its chat.
type pageOwner struct {
	agentbrowser.Owner
	role            string
	planningSession string
	// atWork is set while the planner's turn is queued or running.
	atWork bool
}

// planningAssistantRole is the role the planner chat speaks as.
const planningAssistantRole = "planning-assistant"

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

// findPageOwner reads whose the page is: the attempt's agent's role, or the
// planner turn's chat. sql.ErrNoRows means no such attempt or turn.
func (s *Server) findPageOwner(ctx context.Context, owner agentbrowser.Owner) (pageOwner, error) {
	found := pageOwner{Owner: owner}
	if owner.Kind == agentbrowser.OwnerPlanner {
		found.role = planningAssistantRole
		err := s.db.QueryRowContext(ctx, `SELECT planning_session_id, status IN ('queued', 'running') FROM planning_operations WHERE operation_id = ?`, owner.ID).Scan(&found.planningSession, &found.atWork)
		return found, err
	}
	err := s.db.QueryRowContext(ctx, `SELECT n.required_role FROM attempt_executions a JOIN node_runs n ON n.node_run_id = a.node_run_id WHERE a.attempt_id = ?`, owner.ID).Scan(&found.role)
	return found, err
}

func agentPage(owner pageOwner, page agentbrowser.PageView) gen.AgentPage {
	result := gen.AgentPage{OwnerKind: gen.PageOwnerKind(owner.Kind), OwnerId: owner.ID, Role: owner.role, Address: page.Address, Title: page.Title, Width: page.Width, Height: page.Height}
	if owner.planningSession != "" {
		result.PlanningSessionId = &owner.planningSession
	}
	return result
}

// agentFrame is the data of a frame event: a JPEG of what the agent's page
// shows.
type agentFrame struct {
	Data   string `json:"data"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// agentPointer is the data of a pointer event: where the agent just acted on
// its page, in the page's CSS pixels, for the viewer to show.
type agentPointer struct {
	Action string  `json:"action"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// handleStreamRunAgentView makes the caller a watcher of one agent's or the
// planner's page: its page first and on every change, frames of what it
// shows, where it acts, and a closed event once the attempt or the planner's
// turn ends.
func (s *Server) handleStreamRunAgentView(w http.ResponseWriter, r *http.Request) {
	runID, ok := s.browserRun(w, r)
	if !ok {
		return
	}
	kind := agentbrowser.OwnerKind(r.PathValue("owner_kind"))
	if kind != agentbrowser.OwnerAttempt && kind != agentbrowser.OwnerPlanner {
		s.writeBadRequest(w, "owner_kind must be attempt or planner")
		return
	}
	owner, err := s.findPageOwner(r.Context(), agentbrowser.Owner{Kind: kind, ID: strings.TrimSpace(r.PathValue("owner_id"))})
	if errors.Is(err, sql.ErrNoRows) {
		err = agentbrowser.ErrNotOpen
	}
	var viewer *agentbrowser.Viewer
	if err == nil {
		viewer, err = s.browsers.Watch(runID, owner.Owner)
	}
	if errors.Is(err, agentbrowser.ErrNotOpen) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, err.Error(), "api.run_agent_view", map[string]any{"run_id": runID, "owner_kind": string(kind), "owner_id": owner.ID})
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
			update := viewer.Take()
			if page := update.Page; page != nil && !stream.send("page", agentPage(owner, *page)) {
				return
			}
			if pointer := update.Pointer; pointer != nil && !stream.send("pointer", agentPointer{Action: pointer.Action, X: pointer.Box.X, Y: pointer.Box.Y, Width: pointer.Box.Width, Height: pointer.Box.Height}) {
				return
			}
			if frame := update.Frame; frame != nil && !stream.send("frame", agentFrame{Data: frame.JPEG, Width: frame.Width, Height: frame.Height}) {
				return
			}
			if update.Closed {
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
