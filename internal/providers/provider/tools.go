package provider

// WorkspaceTools returns the tool ceiling for a managed workspace role.
// Backends may offer fewer tools; a role never gives an invocation authority
// to skip workspace policy, durable admission, or command supervision.
func WorkspaceTools(agent string) []string {
	actions := []string{"read", "glob", "grep"}
	switch agent {
	case "builder":
		return append(actions, "edit", "shell")
	case "qa-validator", "security-validator", "resilience-validator":
		return append(actions, "shell")
	default:
		return actions
	}
}
