package api

import (
	"net/http"

	gen "kingdom/internal/apigen"
)

func (s *Server) handleGetAgentTools(w http.ResponseWriter, _ *http.Request) {
	tools := s.agentTools
	response := gen.AgentTools{Folders: []gen.AgentToolFolder{}, ExtraFolders: []string{}, Toolchains: []gen.AgentToolchain{}}
	for _, folder := range tools.Folders {
		item := gen.AgentToolFolder{Path: folder.Entry, Status: gen.AgentToolFolderStatus(folder.Status)}
		if folder.Reason != "" {
			reason := folder.Reason
			item.Reason = &reason
		}
		response.Folders = append(response.Folders, item)
	}
	response.ExtraFolders = append(response.ExtraFolders, tools.Extra...)
	for _, toolchain := range tools.Toolchains {
		item := gen.AgentToolchain{Name: toolchain.Name, Path: toolchain.Path, Status: gen.AgentToolchainStatus(toolchain.Status)}
		if toolchain.Reason != "" {
			reason := toolchain.Reason
			item.Reason = &reason
		}
		if toolchain.Detail != "" {
			detail := toolchain.Detail
			item.Detail = &detail
		}
		if toolchain.Note != "" {
			note := toolchain.Note
			item.Note = &note
		}
		response.Toolchains = append(response.Toolchains, item)
	}
	if tools.Home != "" {
		home := tools.Home
		response.Home = &home
	}
	writeJSON(w, http.StatusOK, response)
}
