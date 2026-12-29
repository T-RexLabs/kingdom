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
	status = strings.TrimSpace(status)
	if label, ok := pageActivityLabel(toolName, status, target); ok {
		return label
	}
	switch status {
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

// pageActivityLabel names a page call by what it did on the page. A
// snapshot's ref names nothing to people, so a click names no element. A
// call whose input has not arrived yet has no target.
func pageActivityLabel(toolName, status, target string) (string, bool) {
	labels, ok := pageLabels[toolName]
	if !ok || status == "failed" || status == "error" {
		return "", false
	}
	done := status == "completed"
	switch {
	case target == "" && done:
		return labels.done, true
	case target == "":
		return labels.active, true
	case done:
		return fmt.Sprintf(labels.doneTarget, target), true
	default:
		return fmt.Sprintf(labels.activeTarget, target), true
	}
}

// pageLabel is how a page or run tool's call reads while it runs and once it
// is done, without its target and with it.
type pageLabel struct{ active, done, activeTarget, doneTarget string }

var pageLabels = map[string]pageLabel{
	"page_open":       {"Opening a page", "Opened a page", "Opening %s", "Opened %s"},
	"page_snapshot":   {"Reading the page", "Read the page", "Reading the page", "Read the page"},
	"page_click":      {"Clicking on the page", "Clicked on the page", "Clicking on the page", "Clicked on the page"},
	"page_type":       {"Typing on the page", "Typed on the page", "Typing %s", "Typed %s"},
	"page_press":      {"Pressing a key", "Pressed a key", "Pressing %s", "Pressed %s"},
	"page_resize":     {"Resizing the page", "Resized the page", "Resizing the page to %s", "Resized the page to %s"},
	"page_console":    {"Reading the page's console", "Read the page's console", "Reading the page's console", "Read the page's console"},
	"page_screenshot": {"Taking a screenshot", "Took a screenshot", "Taking a screenshot %s", "Took a screenshot %s"},
	// The planner's run tools.
	"run_list":        {"Listing the runs", "Listed the runs", "Listing the runs", "Listed the runs"},
	"run_open":        {"Opening a run's page", "Opened a run's page", "Opening %s of a run", "Opened %s of a run"},
	"screenshot_view": {"Viewing a screenshot", "Viewed a screenshot", "Viewing a screenshot", "Viewed a screenshot"},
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
