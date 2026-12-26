package acp

import (
	"encoding/json"
	"fmt"
	"strings"
)

func PhaseActivityLabel(phase string) (string, bool) {
	switch strings.TrimSpace(phase) {
	case "preparation_admitted":
		return "Preparation queued", true
	case "workspace_preparing":
		return "Preparing workspace", true
	case "workspace_prepared":
		return "Workspace prepared", true
	case "provider_launching":
		return "Launching provider", true
	case "provider_session_open":
		return "Opening provider session", true
	case "finalizing":
		return "Finalizing response", true
	default:
		return "", false
	}
}

func NormalizeProgressActivityLabel(label string) (string, bool) {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" {
		return "", false
	}
	if trimmed == "Provider step started" {
		return "Processing", true
	}
	return trimmed, true
}

// ToolActivityLabel names a tool call by what it does to its target. The
// target is ToolTarget's, read from the call's full input; the task list's
// progress comes from the input itself.
func ToolActivityLabel(toolName string, status string, target string, toolInput string) string {
	toolName = strings.TrimSpace(toolName)
	// todowrite carries the agent's full checklist; surface progress instead of
	// dumping the JSON blob. The structured list is rendered separately in the UI.
	if toolName == "todowrite" {
		return todoChecklistLabel(toolInput)
	}
	target = strings.TrimSpace(target)
	switch strings.TrimSpace(status) {
	case "completed":
		if target == "" {
			return "Completed " + toolName
		}
		return completedToolActivityLabel(toolName, target)
	case "failed", "error":
		if target == "" {
			return toolName + " failed"
		}
		return toolName + " failed for " + target
	default:
		if target == "" {
			return "Calling " + toolName
		}
		return activeToolActivityLabel(toolName, target)
	}
}

func todoChecklistLabel(toolInput string) string {
	done, total := todoChecklistCounts(toolInput)
	if total == 0 {
		return "Updated tasks"
	}
	return fmt.Sprintf("Updated tasks · %d of %d", done, total)
}

func todoChecklistCounts(toolInput string) (int, int) {
	trimmed := strings.TrimSpace(toolInput)
	if trimmed == "" {
		return 0, 0
	}
	var payload struct {
		Todos []struct {
			Status string `json:"status"`
		} `json:"todos"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return 0, 0
	}
	done := 0
	for _, todo := range payload.Todos {
		if strings.TrimSpace(todo.Status) == "completed" {
			done++
		}
	}
	return done, len(payload.Todos)
}

func ToolActivityDetail(status string) string {
	switch strings.TrimSpace(status) {
	case "", "running", "completed":
		return ""
	case "failed", "error":
		return "The tool returned a failure state."
	default:
		return strings.TrimSpace(status)
	}
}

func activeToolActivityLabel(toolName string, target string) string {
	switch toolName {
	case "read":
		return "Reading " + target
	case "write":
		return "Writing " + target
	case "edit", "patch":
		return "Editing " + target
	case "glob":
		return "Listing " + target
	case "grep":
		return "Searching " + target
	case "shell":
		return "Running " + target
	case "showcase_publish":
		return "Publishing " + target
	default:
		return "Calling " + toolName + " for " + target
	}
}

func completedToolActivityLabel(toolName string, target string) string {
	switch toolName {
	case "read":
		return "Read " + target
	case "write":
		return "Wrote " + target
	case "edit", "patch":
		return "Edited " + target
	case "glob":
		return "Listed " + target
	case "grep":
		return "Searched " + target
	case "shell":
		return "Ran " + target
	case "showcase_publish":
		return "Published " + target
	default:
		return "Completed " + toolName + " for " + target
	}
}
