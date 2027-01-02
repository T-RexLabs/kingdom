package agenttools

// fileTools are OpenCode's own file tools. Kingdom checks their paths and
// grants each call before OpenCode runs it.
var fileTools = []Tool{
	{Name: "write", Runner: OpenCode, ChangesWorkspace: true, Paths: true},
	{Name: "edit", Runner: OpenCode, ChangesWorkspace: true, Paths: true},
	{Name: "patch", Runner: OpenCode, ChangesWorkspace: true, Paths: true},
	{Name: "read", Runner: OpenCode, Paths: true},
	{Name: "glob", Runner: OpenCode, Paths: true},
	{Name: "grep", Runner: OpenCode, Paths: true},
}
