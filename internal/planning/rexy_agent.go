package planning

import (
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/rexy"
)

// NewRexyAgent uses the same pinned prompts and settlement as OpenCode, but
// replays Kingdom's transcript instead of resuming a provider session.
func NewRexyAgent(binary, model string, authority *providerrequest.Authority) Agent {
	executor := rexy.NewPlanner(binary, model, authority)
	agent := NewOpenCodeAgent(executor, nil)
	agent.replayTranscript = true
	agent.backendEngine = "rexy"
	return agent
}
