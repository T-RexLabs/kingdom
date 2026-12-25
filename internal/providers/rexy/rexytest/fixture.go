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
	script := "#!/bin/sh\nexec " + quoted + " -test.run=^TestRexyFixtureProcess$ -- rexy-fixture\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func RunFixtureProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "rexy-fixture" {
		return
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
