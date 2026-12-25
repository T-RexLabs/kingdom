package agenttools

// Shell is the tool that runs a command under the process guardian.
const Shell = "shell"

var shellTools = []Tool{
	{Name: Shell, Runner: Kingdom, ChangesWorkspace: true},
}
