package api

import (
	"net/http"

	gen "kingdom/internal/apigen"
)

func (s *Server) handleGetAgentTools(w http.ResponseWriter, _ *http.Request) {
	tools := s.agentTools
	response := gen.AgentTools{Folders: []gen.AgentToolFolder{}, ExtraFolders: []string{}}
	for _, folder := range tools.Folders {
		item := gen.AgentToolFolder{Path: folder.Entry, Status: gen.AgentToolFolderStatus(folder.Status)}
		if folder.Reason != "" {
			reason := folder.Reason
			item.Reason = &reason
		}
		response.Folders = append(response.Folders, item)
	}
	response.ExtraFolders = append(response.ExtraFolders, tools.Extra...)
	if tools.Home != "" {
		home := tools.Home
		response.Home = &home
	}
	writeJSON(w, http.StatusOK, response)
}
