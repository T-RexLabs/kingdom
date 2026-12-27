package rexy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/providers/provider"
)

type managedAction struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}
type managedEvent struct {
	Kind, Code, ID, Text string
	Turn                 int
	Calls                []managedAction
}
type managedResult struct {
	Seq                        int
	State, Checkpoint, Profile string
	Event                      *managedEvent
	Effective                  any
}
type managedReceipt struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (c *ManagedClient) submit(ctx context.Context, id, prompt string, cursor workflowCursor) (managedResult, error) {
	var reply managedResult
	method := "send"
	params := map[string]any{"session": id}
	if cursor.source != "" {
		method = "resume"
		params["source"] = cursor.source
		params["checkpoint"] = cursor.checkpoint
	}
	if !utf8.ValidString(prompt) || len(prompt) > 8<<20 {
		return reply, fmt.Errorf("invalid managed prompt")
	}
	if len(prompt) < 512<<10 {
		params["prompt"] = prompt
	} else {
		params["hash"] = fmt.Sprintf("%x", sha256.Sum256([]byte(prompt)))
		for offset := 0; offset < len(prompt); {
			end := min(len(prompt), offset+(512<<10))
			for end < len(prompt) && !utf8.RuneStart(prompt[end]) {
				end--
			}
			if err := c.call(ctx, "chunk", map[string]any{"session": id, "after": offset, "prompt": prompt[offset:end]}, nil); err != nil {
				return reply, err
			}
			offset = end
		}
	}
	err := c.call(ctx, method, params, &reply)
	return reply, err
}

func (c *ManagedClient) wait(ctx context.Context, id string, after int, progress func(string)) (*managedEvent, error) {
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	previous := ""
	for {
		var row managedResult
		if err := c.call(ctx, "events", map[string]any{"session": id, "after": after}, &row); err != nil {
			return nil, err
		}
		c.mu.Lock()
		draft := c.drafts[id]
		delete(c.drafts, id)
		c.mu.Unlock()
		if progress != nil && len(draft) > len(previous) && strings.HasPrefix(draft, previous) {
			progress(draft[len(previous):])
			previous = draft
		}
		if row.Event != nil {
			if row.Seq != after+1 {
				return nil, fmt.Errorf("managed Rexy event gap")
			}
			return row.Event, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *ManagedClient) run(ctx context.Context, req provider.ExecuteRequest, identity providerexecution.RequestIdentity, turn workflowTurn, cursor workflowCursor, tool workflowToolRunner, journal workflowBoundaryJournal) (workflowEvent, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(identity.InstanceID+"\x00"+identity.RequestID)))
	if _, loaded := c.active.LoadOrStore(id, struct{}{}); loaded {
		return workflowEvent{}, fmt.Errorf("managed invocation already active")
	}
	defer c.active.Delete(id)
	if turn.Tools == nil {
		turn.Tools = []workflowTool{}
	}
	profile := map[string]any{"actor": "kingdom", "workspace": identity.SessionID, "role": req.Agent, "model": turn.Model, "system": turn.System, "tools": turn.Tools, "turns": workflowMaxTurns, "calls": workflowMaxCalls}
	if c.effort != "" {
		profile["effort"] = c.effort
	}
	var opened managedResult
	if err := c.call(ctx, "open", map[string]any{"session": id, "profile": profile}, &opened); err != nil {
		return workflowEvent{}, err
	}
	encoded, err := json.Marshal(profile)
	var expected any
	if err != nil || json.Unmarshal(encoded, &expected) != nil || !reflect.DeepEqual(expected, opened.Effective) || len(opened.Profile) != 64 || opened.State != "open" {
		return workflowEvent{}, fmt.Errorf("managed Rexy profile unavailable")
	}
	// Only the original caller may act on a tool proposal. A replay of an
	// admission never grants a second execution, even after a broken pipe.
	var current managedResult
	if err := c.call(ctx, "checkpoint", map[string]any{"session": id}, &current); err != nil {
		return workflowEvent{}, err
	}
	if current.State != "open" {
		return workflowEvent{}, fmt.Errorf("managed invocation already submitted")
	}
	finished := false
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if !finished {
			_ = c.call(cleanup, "interrupt", map[string]any{"session": id}, nil)
		}
		_ = c.call(cleanup, "unsubscribe", map[string]any{"session": id}, nil)
		c.mu.Lock()
		delete(c.drafts, id)
		c.mu.Unlock()
	}()
	if err := c.call(ctx, "subscribe", map[string]any{"session": id}, nil); err != nil {
		return workflowEvent{}, err
	}
	prompt := cursor.history.messages[len(cursor.history.messages)-1].Text
	row, err := c.submit(ctx, id, prompt, cursor)
	if err != nil {
		return workflowEvent{}, err
	}
	for {
		event, err := c.wait(ctx, id, row.Seq, req.OnProgress)
		if err != nil {
			return workflowEvent{}, err
		}
		if err := ctx.Err(); err != nil {
			return workflowEvent{}, err
		}
		if event.Kind == "reply" && event.ID != "" && strings.TrimSpace(event.Text) != "" {
			if journal != nil {
				if err := journal.begin(ctx, cursor.nextTurn); err != nil {
					return workflowEvent{}, err
				}
			}
			finished = true
			return workflowEvent{Kind: "reply", Invocation: turn.Invocation, ID: event.ID, Text: &event.Text}, nil
		}
		if event.Kind != "proposals" || event.Turn != cursor.nextTurn || event.ID == "" {
			return workflowEvent{}, fmt.Errorf("managed Rexy stopped: %s %s", event.Kind, event.Code)
		}
		if err := c.settleBatch(ctx, id, turn.Tools, event, &cursor, tool, journal); err != nil {
			return workflowEvent{}, err
		}
		if err := c.call(ctx, "continue", map[string]any{"session": id, "turn": event.Turn}, &row); err != nil {
			return workflowEvent{}, err
		}
	}
}

func (c *ManagedClient) settleBatch(ctx context.Context, id string, offers []workflowTool, event *managedEvent, cursor *workflowCursor, run workflowToolRunner, journal workflowBoundaryJournal) error {
	if len(event.Calls) == 0 || len(event.Calls) > cursor.remaining || event.Turn >= workflowMaxTurns || run == nil {
		return fmt.Errorf("invalid managed proposal count")
	}
	var proposals []workflowProposal
	for i, call := range event.Calls {
		if call.ID != fmt.Sprintf("%s:%d:%d", id, event.Turn, i) || !workflowJSONObject(call.Arguments) {
			return fmt.Errorf("invalid managed action")
		}
		proposals = append(proposals, workflowProposal{Name: call.Name, Arguments: call.Arguments})
	}
	if err := requireWorkflowOffers(offers, proposals); err != nil {
		return err
	}
	calls := cursor.history.bindCalls(proposals)
	for _, call := range calls {
		if err := preflightManagedCall(call); err != nil {
			return err
		}
	}
	if journal != nil {
		if err := journal.begin(ctx, event.Turn); err != nil {
			return err
		}
	}
	receipts := make([]managedReceipt, 0, len(calls))
	collect := func(ctx context.Context, call workflowCall) (string, bool, error) {
		text, truncated, err := run(ctx, call)
		if err == nil {
			// Bound even the worst JSON escaping of a full batch. The host
			// keeps the original execution receipt independently.
			limit := min(256<<10, (600<<10)/len(calls))
			if len(text) > limit {
				for limit > 0 && !utf8.RuneStart(text[limit]) {
					limit--
				}
				text, truncated = text[:limit], true
			}
			receipts = append(receipts, managedReceipt{event.Calls[call.Ordinal-1].ID, text, truncated})
		}
		return text, truncated, err
	}
	if err := completeWorkflowBatch(ctx, &cursor.history, calls, collect); err != nil {
		return err
	}
	var settled managedResult
	// All effects are now settled. Cancellation can stop continuation,
	// but must not prevent delivery of an already earned receipt.
	settle, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if err := c.call(settle, "tools.resolve", map[string]any{"session": id, "turn": event.Turn, "receipts": receipts}, &settled); err != nil {
		return err
	}
	if settled.State != "settled" || settled.Checkpoint == "" {
		return fmt.Errorf("managed tools not settled")
	}
	cursor.nextTurn++
	cursor.remaining -= len(calls)
	cursor.source = id
	cursor.checkpoint = settled.Checkpoint
	if journal != nil {
		return journal.complete(ctx, event.Turn, *cursor)
	}
	return nil
}

// Validate the entire batch before clearing the previous boundary or making
// a grant. The authority still checks ownership and paths at execution time.
func preflightManagedCall(call workflowCall) error {
	var err error
	switch call.Proposal.Name {
	case "edit":
		_, err = parseWorkflowEdit(call)
	case "read":
		_, err = parseWorkflowRead(call)
	case "glob":
		_, err = parseWorkflowGlob(call)
	case "grep":
		_, _, err = parseWorkflowGrep(call)
	case "shell":
		_, err = parseWorkflowCommand(call)
	default:
		return fmt.Errorf("unsupported managed tool")
	}
	return err
}
