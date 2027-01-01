package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/core/errorcatalog"
	"kingdom/internal/netaccess"
	"kingdom/internal/state"
)

func (s *Server) handleListAllowedHosts(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requirePrincipal(w, r, "api.allowed_hosts"); !ok {
		return
	}
	hosts, err := state.ListAllowedHosts(r.Context(), s.db)
	if err != nil {
		s.writeInternalError(w, "list allowed hosts failed")
		return
	}
	response := gen.AllowedHostList{Hosts: make([]gen.AllowedHost, 0, len(hosts))}
	for _, host := range hosts {
		response.Hosts = append(response.Hosts, presentAllowedHost(host))
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleAddAllowedHost(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requirePrincipal(w, r, "api.allowed_hosts"); !ok {
		return
	}
	var request gen.AddAllowedHostRequest
	if err := decodeStrictJSON(r, &request); err != nil {
		s.writeBadRequest(w, err.Error())
		return
	}
	host, err := netaccess.ParseHost(request.Host)
	if err != nil {
		s.writeBadRequest(w, sentence(err.Error()))
		return
	}
	entry, added, err := state.AddAllowedHost(r.Context(), s.db, host.String(), s.now().UTC().Format(time.RFC3339))
	if errors.Is(err, state.ErrAllowedHostsFull) {
		s.writeBadRequest(w, fmt.Sprintf("Allowed Hosts holds at most %d hosts. Remove one to add another.", state.MaxAllowedHosts))
		return
	}
	if err != nil {
		s.writeInternalError(w, "add allowed host failed")
		return
	}
	status := http.StatusOK
	if added {
		status = http.StatusCreated
	}
	writeJSON(w, status, presentAllowedHost(entry))
}

func (s *Server) handleRemoveAllowedHost(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requirePrincipal(w, r, "api.allowed_hosts"); !ok {
		return
	}
	host := r.PathValue("host")
	removed, err := state.RemoveAllowedHost(r.Context(), s.db, host)
	if err != nil {
		s.writeInternalError(w, "remove allowed host failed")
		return
	}
	if !removed {
		writeCanonicalError(w, http.StatusNotFound, errorcatalog.CodeDependencyBlocked, "That host isn't in Allowed Hosts.", "api.allowed_hosts", map[string]any{"host": host})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func presentAllowedHost(entry state.AllowedHost) gen.AllowedHost {
	host, _ := netaccess.ParseHost(entry.Host)
	return gen.AllowedHost{Host: entry.Host, Local: host.Local(), CreatedAt: mustParseRFC3339(entry.CreatedAt)}
}

// sentence turns a netaccess reason into a sentence people read in Settings.
func sentence(reason string) string {
	if reason == "" {
		return reason
	}
	return strings.ToUpper(reason[:1]) + reason[1:] + "."
}
