package agenttools

// WebSearch is OpenCode's own web search. It goes from OpenCode straight to
// the search service, not through Kingdom's proxy, so a request is offered it
// only when its run or planner chat has Internet Access; it names no files.
const WebSearch = "websearch"

var searchTools = []Tool{
	{Name: WebSearch, Runner: OpenCode},
}
