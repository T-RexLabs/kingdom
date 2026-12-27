package rexytest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type rexyTurn struct {
	Invocation string `json:"invocation"`
	Model      string `json:"model"`
	System     string `json:"system"`
	Prompt     string `json:"prompt"`
}

type rexyEvent struct {
	Kind       string `json:"kind"`
	Invocation string `json:"invocation,omitempty"`
	ID         string `json:"id,omitempty"`
	Text       string `json:"text"`
}

func Binary(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rexy-fixture")
	quoted := "'" + strings.ReplaceAll(self, "'", "'\"'\"'") + "'"
	script := "#!/bin/sh\nexec " + quoted + " -test.run=^TestRexyFixtureProcess$ -- \"$@\" rexy-fixture\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func RunFixtureProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "rexy-fixture" {
		return
	}
	if os.Args[len(os.Args)-2] == "--workflow-turn-v1" {
		runWorkflowFixture()
		os.Exit(0)
	}
	var turn rexyTurn
	input := json.NewDecoder(os.Stdin)
	input.DisallowUnknownFields()
	if err := input.Decode(&turn); err != nil {
		os.Exit(2)
	}
	output := json.NewEncoder(os.Stdout)
	reply := rexyEvent{Kind: "reply", Invocation: turn.Invocation, ID: "reply-" + turn.Invocation, Text: "  First canonical reply.\n"}
	switch {
	case turn.Prompt == "cancel" || turn.Model == "fixture-advisor-cancel":
		_ = output.Encode(rexyEvent{Kind: "draft", Text: strconv.Itoa(os.Getpid())})
		time.Sleep(time.Minute)
	case strings.Contains(turn.Prompt, "Fixture waits for cancellation"):
		_ = output.Encode(rexyEvent{Kind: "draft", Text: "Sidecar waiting"})
		time.Sleep(time.Minute)
	case turn.Prompt == "malformed":
		fmt.Println("not json")
	case turn.Prompt == "mismatch":
		reply.Invocation = "another-turn"
		_ = output.Encode(reply)
	case turn.Prompt == "late":
		_ = output.Encode(reply)
		_ = output.Encode(rexyEvent{Kind: "draft", Text: "late draft"})
	case turn.Prompt == "nonzero":
		_ = output.Encode(reply)
		os.Exit(3)
	case turn.Prompt == "missing":
	case turn.Model == "fixture-advisor-invalid":
		reply.Invocation = "another-turn"
		_ = output.Encode(reply)
	case turn.Model == "fixture-advisor":
		if turn.Invocation == "" || turn.System == "" || !strings.Contains(turn.Prompt, "dispatch run") {
			os.Exit(6)
		}
		reply.Text = "Canonical architecture advice."
		_ = output.Encode(reply)
	case strings.Contains(turn.Prompt, "Second fixture input"):
		if !strings.Contains(turn.Prompt, "First fixture input") || !strings.Contains(turn.Prompt, "First canonical reply.") {
			os.Exit(4)
		}
		reply.Text = "Second canonical reply."
		_ = output.Encode(reply)
	default:
		if turn.Model != "fixture-model" || turn.System == "" || !strings.Contains(turn.Prompt, "First fixture input") {
			os.Exit(5)
		}
		_ = output.Encode(rexyEvent{Kind: "draft", Text: "First "})
		_ = output.Encode(rexyEvent{Kind: "draft", Text: "First canonical reply."})
		_ = output.Encode(reply)
	}
	os.Exit(0)
}

type workflowFixtureTurn struct {
	Invocation string `json:"invocation"`
	Model      string `json:"model"`
	System     string `json:"system"`
	Messages   []struct {
		Kind     string `json:"kind"`
		Text     string `json:"text"`
		ActionID string `json:"action_id"`
	} `json:"messages"`
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

func runWorkflowFixture() {
	var turn workflowFixtureTurn
	if err := json.NewDecoder(os.Stdin).Decode(&turn); err != nil {
		os.Exit(2)
	}
	if turn.Model == "fixture-model" {
		runInstalledWorkflowFixture(turn)
		return
	}
	builder := turn.Model == "fixture-workflow-builder"
	openItems := turn.Model == "fixture-workflow-open-items"
	gate := turn.Model == "fixture-workflow-gate"
	if turn.Invocation == "" || (!builder && !openItems && !gate && turn.Model != "fixture-workflow") || turn.System == "" || len(turn.Messages) == 0 || turn.Messages[0].Kind != "request" || !strings.Contains(turn.Messages[0].Text, "dispatch run") {
		os.Exit(6)
	}
	var readOffered, editOffered bool
	for _, tool := range turn.Tools {
		switch tool.Name {
		case "read":
			readOffered = true
		case "edit":
			editOffered = true
		case "glob", "grep":
		default:
			os.Exit(8)
		}
	}
	if !readOffered || (editOffered && !builder) {
		os.Exit(8)
	}
	snapshotReview := builder && !editOffered
	tool := "read"
	arguments := `{"path":"fixture.txt"}`
	wantResult := "Fixture workspace contents.\n"
	if editOffered {
		tool = "edit"
		arguments = `{"path":"fixture.txt","operation":"replace","old_text":"Fixture workspace contents.","new_text":"Fixture workspace edited."}`
		wantResult = "File contains the requested edit."
	}
	if snapshotReview {
		wantResult = "Fixture workspace edited.\n"
	}
	if len(turn.Messages) == 1 {
		emitWorkflowCall(turn.Invocation, tool, arguments)
		return
	}
	if len(turn.Messages) < 3 || turn.Messages[1].Kind != "tool_intent" || turn.Messages[2].Kind != "tool_result" ||
		turn.Messages[1].ActionID != "turn-1-call-1" || turn.Messages[2].ActionID != turn.Messages[1].ActionID ||
		turn.Messages[2].Text != wantResult {
		os.Exit(9)
	}
	reply := rexyEvent{Kind: "reply", Invocation: turn.Invocation, ID: "fixture-response", Text: "Canonical native workflow reply."}
	if strings.Contains(turn.Messages[0].Text, "Rexy resume fixture") {
		if !continueWorkflowFixture(turn) {
			return
		}
		reply.Text = "Continued from the exact Rexy checkpoint."
	} else if len(turn.Messages) != 3 {
		os.Exit(9)
	}
	if gate || snapshotReview {
		reply.Text = "VERDICT: PASS\nFixture check passed."
	}
	if openItems {
		reply.Text = "## Plan\n- Check the fixture.\n\n## Open Items\n- Confirm the fixture requirements."
		if strings.Contains(turn.Messages[0].Text, "Raised Open Items:") {
			reply.Text = "## Open Items\n- Confirm the fixture requirements."
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(reply); err != nil {
		os.Exit(7)
	}
}

// continueWorkflowFixture rejects the source after its edit and requires a
// new input and a fresh read of the restored workspace before allowing a reply.
func continueWorkflowFixture(turn workflowFixtureTurn) bool {
	switch {
	case len(turn.Messages) == 3:
		if strings.Contains(turn.Messages[0].Text, "incomplete second turn") {
			emitWorkflowCall(turn.Invocation, "read", `{"path":"missing-fixture.txt"}`)
			return false
		}
		os.Exit(3)
	case turn.Messages[3].Kind != "request" || !isWorkflowFixtureContinuation(turn.Messages[3].Text):
		os.Exit(9)
	case len(turn.Messages) == 4 && strings.HasSuffix(turn.Invocation, "-turn-2"):
		emitWorkflowCall(turn.Invocation, "read", `{"path":"fixture.txt"}`)
		return false
	case len(turn.Messages) == 6 && strings.HasSuffix(turn.Invocation, "-turn-3") &&
		turn.Messages[4].Kind == "tool_intent" && turn.Messages[4].ActionID == "turn-4-call-1" &&
		turn.Messages[5].Kind == "tool_result" && turn.Messages[5].ActionID == turn.Messages[4].ActionID &&
		turn.Messages[5].Text == "Fixture workspace edited.\n":
		return true
	default:
		os.Exit(9)
	}
	return false
}

func isWorkflowFixtureContinuation(text string) bool {
	return text == "Continue from the Rexy checkpoint." ||
		(strings.Contains(text, "Saved Checkpoint:\n- Previous attempt: failure") && !strings.Contains(text, "dispatch run"))
}

func emitWorkflowCall(invocation, tool, arguments string) {
	call := struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}{Name: tool, Arguments: json.RawMessage(arguments)}
	proposal := struct {
		Kind       string `json:"kind"`
		Invocation string `json:"invocation"`
		ID         string `json:"id"`
		Calls      []any  `json:"calls"`
	}{
		Kind:       "proposals",
		Invocation: invocation,
		ID:         "fixture-proposal",
		Calls:      []any{call},
	}
	if err := json.NewEncoder(os.Stdout).Encode(proposal); err != nil {
		os.Exit(7)
	}
}
