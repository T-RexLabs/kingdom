package api

import (
	"net/http"
	"strings"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/state"
)

// handleListRunNetworkHosts lists the hosts a run's commands asked for and
// what became of each, for Activity.
func (s *Server) handleListRunNetworkHosts(w http.ResponseWriter, r *http.Request) {
	const action = "api.list_run_network_hosts"
	if _, _, ok := s.requirePrincipal(w, r, action); !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if !s.runExists(r.Context(), runID) {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "run not found", action, map[string]any{"run_id": runID})
		return
	}
	hosts, err := state.RunNetworkHosts(r.Context(), s.db, runID)
	if err != nil {
		s.writeInternalError(w, "list run network hosts failed")
		return
	}
	writeJSON(w, http.StatusOK, networkHostList(hosts))
}

// handleListPlanningSessionNetworkHosts lists the hosts a planning session's
// planner's page calls asked for, for its chat's activity.
func (s *Server) handleListPlanningSessionNetworkHosts(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := s.planningSessionOf(w, r, "api.list_planning_session_network_hosts")
	if !ok {
		return
	}
	hosts, err := state.PlanningNetworkHosts(r.Context(), s.db, sessionID)
	if err != nil {
		s.writeInternalError(w, "list planning session network hosts failed")
		return
	}
	writeJSON(w, http.StatusOK, networkHostList(hosts))
}

func networkHostList(hosts []state.NetworkHost) gen.NetworkHostList {
	response := gen.NetworkHostList{Hosts: make([]gen.NetworkHost, 0, len(hosts))}
	for _, host := range hosts {
		item := gen.NetworkHost{
			CallId: host.CallID, Host: host.Host, Port: host.Port,
			Outcome: gen.NetworkHostOutcome(host.Outcome), Reason: host.Reason, AllowEntry: host.AllowEntry, Requests: host.Requests,
		}
		if host.AttemptID != "" {
			attempt := host.AttemptID
			item.AttemptId = &attempt
		}
		response.Hosts = append(response.Hosts, item)
	}
	return response
}
