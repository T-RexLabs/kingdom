// Package agenttools is the one list of the tools Kingdom admits for agents.
// Admission, settlement, receipt debt, the retry rule and the OpenCode plugin
// all read it, so a tool is added in exactly one place: the file of its family.
package agenttools

// Runner says who runs a tool once Kingdom has admitted it.
type Runner string

const (
	// OpenCode runs the tool itself after Kingdom grants the exact call, and
	// reports a receipt when it ends.
	OpenCode Runner = "opencode"
	// Kingdom runs the tool through its gateway, for example a shell command
	// under the process guardian.
	Kingdom Runner = "kingdom"
)

// Tool is one tool an agent may be offered.
type Tool struct {
	Name   string
	Runner Runner
	// ChangesWorkspace is set when the tool can change the workspace. Only such
	// a tool leaves an unknown effect behind when its receipt is missing, makes
	// an attempt unsafe to repeat, and is refused Git metadata.
	ChangesWorkspace bool
}
