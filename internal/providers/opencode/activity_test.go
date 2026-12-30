package opencode

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func projectEvents(t *testing.T, events ...string) []ExecuteActivityObservation {
	t.Helper()
	var observed []ExecuteActivityObservation
	projector := newActivityProjector("invocation", func(o ExecuteActivityObservation) { observed = append(observed, o) })
	for _, event := range events {
		projector.project(json.RawMessage(event))
	}
	return observed
}

func TestActivityReportsOnlyWhatTheProviderEmitted(t *testing.T) {
	observed := projectEvents(t,
		`{"type":"session.step.started","created":1792359424000,"data":{"assistantMessageID":"msg_a"}}`,
		`{"type":"session.text.delta","created":1792359424001,"data":{"delta":"x"}}`,
		`{"type":"session.text.ended","created":1792359424002,"data":{"assistantMessageID":"msg_a","ordinal":0,"text":"  "}}`,
		`{"type":"session.text.ended","created":1792359424003,"data":{"assistantMessageID":"msg_a","ordinal":1,"text":"hello"}}`,
		`{"type":"session.step.ended","created":1792359424004,"data":{"assistantMessageID":"msg_a","tokens":{"input":0,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
		`{"type":"session.step.ended","created":1792359424005,"data":{"assistantMessageID":"msg_a","tokens":{"input":3,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
		`{"type":"session.usage.updated","created":1792359424006,"data":{}}`,
		`not json`,
	)
	var kinds []string
	for _, o := range observed {
		kinds = append(kinds, o.Kind)
	}
	if strings.Join(kinds, ",") != "progress,message,progress" {
		t.Fatalf("kinds %v", kinds)
	}
	message := observed[1]
	if message.ProviderPartID != "msg_a:1" || message.Message.PreviewText() != "hello" || message.InvocationID != "invocation" {
		t.Fatalf("message %#v", message)
	}
	if want := time.UnixMilli(1792359424003).UTC().Format(time.RFC3339); message.OccurredAt != want {
		t.Fatalf("occurred %q want %q", message.OccurredAt, want)
	}
	if observed[0].Label != "Provider step started" || observed[2].Label != "Provider Step Completed" {
		t.Fatalf("labels %q %q", observed[0].Label, observed[2].Label)
	}
}

func TestActivityFollowsAToolCallToItsOutcome(t *testing.T) {
	observed := projectEvents(t,
		`{"type":"session.tool.input.started","created":1792359424000,"data":{"id":"call_1","name":"shell"}}`,
		`{"type":"session.tool.called","created":1792359424001,"data":{"id":"call_1","input":{"command":"false"}}}`,
		// As OpenCode sends it: the reason is the error's message.
		`{"type":"session.tool.failed","created":1792359424002,"data":{"id":"call_1","error":{"type":"unknown","message":"the run's app is crashed: the server exited with status 1"},"executed":true}}`,
		`{"type":"session.tool.failed","created":1792359424003,"data":{"id":"call_2"}}`,
	)
	var statuses []string
	for _, o := range observed {
		if o.ToolCallID == "call_1" {
			statuses = append(statuses, o.ToolName+":"+o.ToolStatus)
		}
	}
	if strings.Join(statuses, ",") != "shell:pending,shell:running,shell:error" {
		t.Fatalf("statuses %v", statuses)
	}
	if observed[1].Input.PreviewText() != `{"command":"false"}` || observed[2].Output.PreviewText() != "the run's app is crashed: the server exited with status 1" {
		t.Fatalf("content %#v", observed)
	}
	if observed[3].Output.Availability != "not_provided" {
		t.Fatalf("an outcome without output claimed output: %#v", observed[3].Output)
	}
}

// Recorded OpenCode failures give their reason only as the error's message, so
// that is what a failed call shows.
func TestActivityShowsTheReasonOpenCodeGivesForAFailedTool(t *testing.T) {
	for _, file := range []string{"failed.json", "interrupted.json"} {
		raw, err := os.ReadFile("protocol/testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var recording struct {
			Events []json.RawMessage `json:"events"`
		}
		if err := json.Unmarshal(raw, &recording); err != nil {
			t.Fatal(err)
		}
		failures := 0
		for _, event := range recording.Events {
			var failed struct {
				Type string `json:"type"`
				Data struct {
					Error struct {
						Message string `json:"message"`
					} `json:"error"`
				} `json:"data"`
			}
			if err := json.Unmarshal(event, &failed); err != nil || failed.Type != "session.tool.failed" {
				continue
			}
			failures++
			observed := projectEvents(t, string(event))
			if len(observed) != 1 || failed.Data.Error.Message == "" || observed[0].Output.PreviewText() != failed.Data.Error.Message {
				t.Fatalf("%s: observed %#v, want the reason %q", file, observed, failed.Data.Error.Message)
			}
		}
		if failures == 0 {
			t.Fatalf("%s holds no failed tool", file)
		}
	}
}

// The UI shows a call by its latest event, so its outcome repeats what the
// call was given and what it acts on, however long the input.
func TestActivityOutcomeDescribesTheWholeCall(t *testing.T) {
	input, err := json.Marshal(map[string]string{"content": strings.Repeat("x", 6000), "path": "src/app.ts"})
	if err != nil {
		t.Fatal(err)
	}
	observed := projectEvents(t,
		`{"type":"session.tool.input.started","created":1792359424000,"data":{"id":"call_1","name":"write"}}`,
		`{"type":"session.tool.called","created":1792359424001,"data":{"id":"call_1","input":`+string(input)+`}}`,
		`{"type":"session.tool.success","created":1792359424002,"data":{"id":"call_1","content":[{"type":"text","text":"Wrote src/app.ts"}]}}`,
		`{"type":"session.tool.success","created":1792359424003,"data":{"id":"call_1"}}`,
	)
	running, done := observed[1], observed[2]
	for _, o := range []ExecuteActivityObservation{running, done} {
		if o.ToolTitle != "src/app.ts" || o.Input.SHA256 == "" || o.Input.SHA256 != running.Input.SHA256 || *o.Input.ByteLength != int64(len(input)) {
			t.Fatalf("%s event title %q input %#v", o.ToolStatus, o.ToolTitle, o.Input)
		}
	}
	if done.Output.PreviewText() != "Wrote src/app.ts" {
		t.Fatalf("output %#v", done.Output)
	}
	// The call ended: a repeated outcome no longer knows it.
	if late := observed[3]; late.ToolName != "" || late.ToolTitle != "" || late.Input.Availability != "not_provided" {
		t.Fatalf("an ended call was remembered: %#v", late)
	}
}

func TestActivityKeepsACallsInputWhenItsStartRepeats(t *testing.T) {
	observed := projectEvents(t,
		`{"type":"session.tool.input.started","created":1792359424000,"data":{"id":"call_1","name":"read"}}`,
		`{"type":"session.tool.called","created":1792359424001,"data":{"id":"call_1","input":{"path":"src/app.ts"}}}`,
		`{"type":"session.tool.input.started","created":1792359424002,"data":{"id":"call_1","name":"read"}}`,
		`{"type":"session.tool.success","created":1792359424003,"data":{"id":"call_1"}}`,
	)
	if done := observed[3]; done.ToolTitle != "src/app.ts" || done.Input.PreviewText() != `{"path":"src/app.ts"}` {
		t.Fatalf("outcome lost the call's input: title %q input %#v", done.ToolTitle, done.Input)
	}
}

func TestEventFeedDeliversInOrderAndEnds(t *testing.T) {
	feed := newEventFeed()
	feed.push(json.RawMessage(`1`))
	feed.push(json.RawMessage(`2`))
	feed.close()
	for _, want := range []string{"1", "2"} {
		if raw, ok := feed.next(context.Background()); !ok || string(raw) != want {
			t.Fatalf("event %s ok=%v", raw, ok)
		}
	}
	if _, ok := feed.next(context.Background()); ok {
		t.Fatal("a closed, drained feed produced an event")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := newEventFeed().next(ctx); ok {
		t.Fatal("an empty feed ignored its context")
	}
}
