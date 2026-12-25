package agenttools

// fileTools are OpenCode's own file tools. Kingdom checks their paths and
// grants each call before OpenCode runs it.
var fileTools = []Tool{
	{Name: "write", Runner: OpenCode, ChangesWorkspace: true},
	{Name: "edit", Runner: OpenCode, ChangesWorkspace: true},
	{Name: "patch", Runner: OpenCode, ChangesWorkspace: true},
	{Name: "read", Runner: OpenCode},
	{Name: "glob", Runner: OpenCode},
	{Name: "grep", Runner: OpenCode},
}
