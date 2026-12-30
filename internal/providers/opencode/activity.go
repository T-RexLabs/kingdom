package opencode

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"kingdom/internal/acp"
	"kingdom/internal/core/providerexecution"
)

// activityProjector turns live V2 session events into the activity the UI
// shows. It reports only what the provider emitted and never adds detail.
type activityProjector struct {
	invocationID string
	calls        map[string]toolCall
	emit         func(ExecuteActivityObservation)
}

// toolCall is what the projector knows of a call until it ends. OpenCode
// reports a call's input once, but the UI shows a call by its latest event, so
// every later event of the call carries the input and its target again.
type toolCall struct {
	name   string
	input  providerexecution.ActivityContent
	target string
}

func newActivityProjector(invocationID string, emit func(ExecuteActivityObservation)) *activityProjector {
	return &activityProjector{invocationID: invocationID, calls: map[string]toolCall{}, emit: emit}
}

type activityEvent struct {
	Type    string `json:"type"`
	Created int64  `json:"created"`
	Data    struct {
		AssistantMessageID string          `json:"assistantMessageID"`
		Ordinal            int             `json:"ordinal"`
		ID                 string          `json:"id"`
		Name               string          `json:"name"`
		Text               string          `json:"text"`
		Input              json.RawMessage `json:"input"`
		Content            []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		// Error says why a tool failed: OpenCode sends the reason there, not in content.
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Tokens *struct {
			Input     int64 `json:"input"`
			Output    int64 `json:"output"`
			Reasoning int64 `json:"reasoning"`
			Cache     struct {
				Read  int64 `json:"read"`
				Write int64 `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
	} `json:"data"`
}

func (p *activityProjector) project(raw json.RawMessage) {
	var event activityEvent
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	observation := ExecuteActivityObservation{
		InvocationID: p.invocationID,
		OccurredAt:   time.UnixMilli(event.Created).UTC().Format(time.RFC3339),
		Input:        providerexecution.ActivityContent{Availability: "not_provided"},
		Output:       providerexecution.ActivityContent{Availability: "not_provided"},
		Reasoning:    providerexecution.ActivityContent{Availability: "not_provided"},
		Message:      providerexecution.ActivityContent{Availability: "not_provided"},
	}
	partID := fmt.Sprintf("%s:%d", event.Data.AssistantMessageID, event.Data.Ordinal)
	switch event.Type {
	case "session.step.started":
		observation.Kind, observation.Label = ExecuteActivityKindProgress, "Provider step started"
	case "session.step.ended":
		if tokens := event.Data.Tokens; tokens == nil || tokens.Input+tokens.Output+tokens.Reasoning+tokens.Cache.Read+tokens.Cache.Write == 0 {
			return
		}
		observation.Kind, observation.Label = ExecuteActivityKindProgress, "Provider Step Completed"
	case "session.text.ended":
		if strings.TrimSpace(event.Data.Text) == "" {
			return
		}
		observation.Kind, observation.ProviderPartID = ExecuteActivityKindMessage, partID
		observation.Message = providerexecution.ActivityText(event.Data.Text)
	case "session.reasoning.ended":
		if strings.TrimSpace(event.Data.Text) == "" {
			return
		}
		observation.Kind, observation.ProviderPartID = ExecuteActivityKindReasoning, partID
		observation.Reasoning = providerexecution.ActivityText(event.Data.Text)
	case "session.tool.input.started":
		call, known := p.calls[event.Data.ID]
		if !known {
			call.input = providerexecution.ActivityContent{Availability: "not_provided"}
		}
		call.name = event.Data.Name
		p.calls[event.Data.ID] = call
		p.tool(&observation, event, "pending")
	case "session.tool.called":
		if len(event.Data.Input) > 0 {
			call := p.calls[event.Data.ID]
			call.input, call.target = providerexecution.ActivityText(string(event.Data.Input)), acp.ToolTarget(call.name, string(event.Data.Input))
			p.calls[event.Data.ID] = call
		}
		p.tool(&observation, event, "running")
	case "session.tool.success":
		p.tool(&observation, event, "completed")
		observation.Output = toolOutput(event)
		delete(p.calls, event.Data.ID)
	case "session.tool.failed":
		p.tool(&observation, event, "error")
		observation.Output = failureOutput(event)
		delete(p.calls, event.Data.ID)
	default:
		return
	}
	p.emit(observation)
}

func (p *activityProjector) tool(observation *ExecuteActivityObservation, event activityEvent, status string) {
	observation.Kind, observation.ProviderPartID = ExecuteActivityKindTool, event.Data.ID
	observation.ToolCallID, observation.ToolStatus = event.Data.ID, status
	if call, ok := p.calls[event.Data.ID]; ok {
		observation.ToolName, observation.Input, observation.ToolTitle = call.name, call.input, call.target
	}
}

// failureOutput is why the tool failed, as the provider said it.
func failureOutput(event activityEvent) providerexecution.ActivityContent {
	if event.Data.Error == nil || strings.TrimSpace(event.Data.Error.Message) == "" {
		return providerexecution.ActivityContent{Availability: "not_provided"}
	}
	return providerexecution.ActivityText(event.Data.Error.Message)
}

func toolOutput(event activityEvent) providerexecution.ActivityContent {
	var text strings.Builder
	for _, item := range event.Data.Content {
		if item.Type == "text" {
			text.WriteString(item.Text)
		}
	}
	if text.Len() == 0 {
		return providerexecution.ActivityContent{Availability: "not_provided"}
	}
	return providerexecution.ActivityText(text.String())
}
