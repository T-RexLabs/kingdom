package rexy

import (
	"encoding/json"
	"fmt"
	"strings"
)

// workflowHistory is model context. Its messages never authorize effects;
// continuation requires a separate durable boundary and workspace checkpoint.
type workflowHistory struct {
	messages []workflowMessage
}

func newWorkflowHistory(prompt string) workflowHistory {
	return workflowHistory{messages: []workflowMessage{{Sequence: 1, Kind: "request", Text: prompt}}}
}

// workflowCall is assigned by Kingdom, not taken from a provider response ID.
// The pair of message and call IDs is scoped to the bound provider request.
type workflowCall struct {
	TurnInputSequence int64
	Ordinal           int
	Proposal          workflowProposal
}

func (c workflowCall) messageID() string {
	return fmt.Sprintf("turn-%d", c.TurnInputSequence)
}

func (c workflowCall) callID() string {
	return fmt.Sprintf("%s-call-%d", c.messageID(), c.Ordinal)
}

func (h workflowHistory) bindCalls(proposals []workflowProposal) []workflowCall {
	sequence := int64(len(h.messages))
	calls := make([]workflowCall, 0, len(proposals))
	for index, proposal := range proposals {
		calls = append(calls, workflowCall{
			TurnInputSequence: sequence,
			Ordinal:           index + 1,
			Proposal:          proposal,
		})
	}
	return calls
}

// A caller supplies a completion only after settling the call with Kingdom.
// Truncation here concerns model context, not the underlying execution receipt.
type workflowCallResult struct {
	Call      workflowCall
	Text      string
	Truncated bool
}

type workflowSavedIntent struct {
	Name              string `json:"name"`
	Arguments         string `json:"arguments"`
	TurnInputSequence int64  `json:"turn_input_sequence"`
}

// appendCompleted records the whole batch or none of it. The SDK needs intents
// before results and separates adjacent batches by their input sequence.
func (h *workflowHistory) appendCompleted(expected int, results []workflowCallResult) error {
	if len(h.messages) == 0 || len(results) == 0 {
		return fmt.Errorf("Rexy history requires a prompt and a completed tool batch")
	}
	if len(results) != expected {
		return fmt.Errorf("Rexy tool batch is incomplete")
	}
	sequence := int64(len(h.messages))
	batch := make([]workflowMessage, 0, 2*len(results))
	for index, result := range results {
		call := result.Call
		if call.TurnInputSequence != sequence || call.Ordinal != index+1 {
			return fmt.Errorf("Rexy tool result does not belong to the current batch")
		}
		intent, err := workflowIntentMessage(sequence+int64(index)+1, call)
		if err != nil {
			return err
		}
		batch = append(batch, intent)
	}
	for index, result := range results {
		batch = append(batch, workflowMessage{
			Sequence:  sequence + int64(len(results)+index) + 1,
			Kind:      "tool_result",
			Text:      result.Text,
			Truncated: result.Truncated,
			ActionID:  result.Call.callID(),
		})
	}
	h.messages = append(h.messages, batch...)
	return nil
}

func workflowIntentMessage(sequence int64, call workflowCall) (workflowMessage, error) {
	if strings.TrimSpace(call.Proposal.Name) == "" || !workflowJSONObject(call.Proposal.Arguments) {
		return workflowMessage{}, fmt.Errorf("invalid tool input in Rexy history")
	}
	// SavedIntent expects JSON arguments inside a string, preserving the
	// admitted payload without a decode/re-encode through floating point.
	text, err := json.Marshal(workflowSavedIntent{
		Name:              call.Proposal.Name,
		Arguments:         string(call.Proposal.Arguments),
		TurnInputSequence: call.TurnInputSequence,
	})
	if err != nil {
		return workflowMessage{}, err
	}
	return workflowMessage{
		Sequence: sequence,
		Kind:     "tool_intent",
		Text:     string(text),
		ActionID: call.callID(),
	}, nil
}
