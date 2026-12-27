package rexy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	workflowTurnFlag    = "--workflow-turn-v1"
	workflowInputLimit  = 32 << 20
	workflowStreamLimit = 32 << 20
	workflowEventLimit  = 2 << 20
)

// These types mirror the pinned SDK's model input. They carry no workspace
// path, execution callbacks, lease, or command authority.
type workflowTurn struct {
	Invocation string            `json:"invocation"`
	Model      string            `json:"model"`
	System     string            `json:"system"`
	Messages   []workflowMessage `json:"messages"`
	Tools      []workflowTool    `json:"tools"`
}

type workflowMessage struct {
	Sequence    int64  `json:"sequence"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	Truncated   bool   `json:"truncated"`
	ActionID    string `json:"action_id,omitempty"`
	ActionState string `json:"action_state,omitempty"`
}

type workflowTool struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Arguments   json.RawMessage `json:"arguments"`
}

type workflowProposal struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type workflowEvent struct {
	Kind       string             `json:"kind"`
	Invocation string             `json:"invocation,omitempty"`
	ID         string             `json:"id,omitempty"`
	Text       *string            `json:"text,omitempty"`
	Calls      []workflowProposal `json:"calls,omitempty"`
}

func runWorkflowTurn(ctx context.Context, binary string, turn workflowTurn, progress func(string)) (workflowEvent, error) {
	if strings.TrimSpace(turn.Invocation) == "" || strings.TrimSpace(turn.Model) == "" {
		return workflowEvent{}, fmt.Errorf("Rexy workflow turn requires an invocation and model")
	}
	if turn.Messages == nil {
		turn.Messages = []workflowMessage{}
	}
	if turn.Tools == nil {
		turn.Tools = []workflowTool{}
	}
	offered := make(map[string]struct{}, len(turn.Tools))
	for _, tool := range turn.Tools {
		_, duplicate := offered[tool.Name]
		if duplicate || strings.TrimSpace(tool.Name) == "" || strings.TrimSpace(tool.Version) == "" || !workflowJSONObject(tool.Arguments) {
			return workflowEvent{}, fmt.Errorf("invalid Rexy workflow tool offer")
		}
		offered[tool.Name] = struct{}{}
	}
	input, err := json.Marshal(turn)
	if err != nil {
		return workflowEvent{}, err
	}
	if len(input) > workflowInputLimit {
		return workflowEvent{}, fmt.Errorf("Rexy workflow input exceeds %d bytes", workflowInputLimit)
	}
	return runSidecar(ctx, binary, []string{workflowTurnFlag}, input, func(source io.Reader) (workflowEvent, error) {
		return readWorkflowEvents(source, turn.Invocation, offered, progress)
	})
}

func readWorkflowEvents(source io.Reader, invocation string, offered map[string]struct{}, progress func(string)) (workflowEvent, error) {
	input := &io.LimitedReader{R: source, N: workflowStreamLimit + 1}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), workflowEventLimit)
	var terminal workflowEvent
	var draft string
	for scanner.Scan() {
		if terminal.Kind != "" {
			return workflowEvent{}, fmt.Errorf("event after Rexy workflow terminal result")
		}
		event, err := decodeWorkflowEvent(scanner.Bytes(), invocation, offered)
		if err != nil {
			return workflowEvent{}, err
		}
		if event.Kind != "draft" {
			terminal = event
			continue
		}
		delta, err := rexyDraftDelta(draft, *event.Text)
		if err != nil {
			return workflowEvent{}, err
		}
		draft = *event.Text
		if progress != nil && delta != "" {
			progress(delta)
		}
	}
	if input.N == 0 {
		return workflowEvent{}, fmt.Errorf("Rexy workflow event stream exceeds %d bytes", workflowStreamLimit)
	}
	if err := scanner.Err(); err != nil {
		return workflowEvent{}, fmt.Errorf("read Rexy workflow event stream: %w", err)
	}
	if terminal.Kind == "" {
		return workflowEvent{}, fmt.Errorf("Rexy workflow sidecar exited without a terminal result")
	}
	return terminal, nil
}

func decodeWorkflowEvent(line []byte, invocation string, offered map[string]struct{}) (workflowEvent, error) {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	var event workflowEvent
	if err := decoder.Decode(&event); err != nil || !json.Valid(line) {
		return workflowEvent{}, fmt.Errorf("invalid Rexy workflow event")
	}
	if event.Kind == "draft" && event.Text != nil && event.Invocation == "" && event.ID == "" && event.Calls == nil {
		return event, nil
	}
	if event.Invocation != invocation || strings.TrimSpace(event.ID) == "" {
		return workflowEvent{}, fmt.Errorf("Rexy workflow result does not match the bound turn")
	}
	switch event.Kind {
	case "reply":
		if event.Text != nil && strings.TrimSpace(*event.Text) != "" && event.Calls == nil {
			return event, nil
		}
	case "proposals":
		if event.Text == nil && len(event.Calls) != 0 {
			for _, call := range event.Calls {
				if _, ok := offered[call.Name]; !ok || !workflowJSONObject(call.Arguments) {
					return workflowEvent{}, fmt.Errorf("Rexy workflow proposal is invalid or was not offered")
				}
			}
			return event, nil
		}
	}
	return workflowEvent{}, fmt.Errorf("invalid Rexy workflow terminal result")
}

func workflowJSONObject(raw json.RawMessage) bool {
	value := bytes.TrimSpace(raw)
	return len(value) != 0 && value[0] == '{' && json.Valid(value)
}
