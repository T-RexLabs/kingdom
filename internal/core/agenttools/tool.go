// Package agenttools is the one list of the tools Kingdom admits for agents:
// which tools exist, who runs each one and whether it can change the
// workspace. Admission, settlement, receipt debt, the retry rule and the
// OpenCode plugin read it instead of keeping their own lists. Each family of
// tools has its own file. A new tool still needs its own implementation and
// the roles that may use it.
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
	// Paths is set for a tool whose calls name the files and folders they
	// use: OpenCode's file tools. Kingdom checks each path before the call
	// runs, and the call waits for a running command.
	Paths bool
}
