package agenttools

import "slices"

// Permissions returns the actions an agent may use: OpenCode's own reads,
// edit and the shell; showcase, which offers showcase_publish; page_open, with
// which a run's agents open their own run's pages and web pages, and the
// planner web pages; runs, with which the planner lists the project's runs and
// opens one's page; and page, the tools that act on the page opened. A request whose model accepts images also gets
// screenshot, and the planner run_screenshot. Every other action, including
// background work and subagents, stays denied.
func Permissions(agent string) []string {
	actions := []string{"read", "glob", "grep"}
	switch agent {
	case "builder":
		return append(actions, "edit", Shell, "showcase", PageOpen, "page")
	case "reviewer":
		return append(actions, PageOpen, "page")
	case "ux-reviewer":
		return append(actions, Shell, PageOpen, "page")
	case "plan-author":
		return append(actions, "showcase", PageOpen, "page")
	case "planning-assistant":
		return append(actions, "showcase", "runs", PageOpen, "page")
	case "qa-validator", "security-validator":
		return append(actions, Shell, PageOpen, "page")
	default:
		return actions
	}
}

// RunsCommands reports whether the agent is given a shell. The agent's prompt
// says what its workspace allows from this, so the two cannot drift apart.
func RunsCommands(agent string) bool {
	return slices.Contains(Permissions(agent), Shell)
}
