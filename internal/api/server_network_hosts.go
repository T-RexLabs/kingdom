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
	response := gen.NetworkHostList{Hosts: make([]gen.NetworkHost, 0, len(hosts))}
	for _, host := range hosts {
		response.Hosts = append(response.Hosts, gen.NetworkHost{
			AttemptId: host.AttemptID, CallId: host.CallID, Host: host.Host, Port: host.Port,
			Outcome: gen.NetworkHostOutcome(host.Outcome), Reason: host.Reason, AllowEntry: host.AllowEntry, Requests: host.Requests,
		})
	}
	writeJSON(w, http.StatusOK, response)
}
