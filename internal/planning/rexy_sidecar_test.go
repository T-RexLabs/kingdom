package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func rexyFixtureBinary(t *testing.T) string {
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

func TestRexyFixtureProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "rexy-fixture" {
		return
	}
	var turn rexyTurn
	if err := json.NewDecoder(os.Stdin).Decode(&turn); err != nil {
		os.Exit(2)
	}
	output := json.NewEncoder(os.Stdout)
	reply := rexyEvent{Kind: "reply", Invocation: turn.Invocation, ID: "reply-" + turn.Invocation, Text: "  First canonical reply.\n"}
	switch {
	case turn.Prompt == "cancel":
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

func TestRexySidecarStreamsDeltas(t *testing.T) {
	var deltas []string
	turn := rexyTurn{Invocation: "stream", Model: "fixture-model", System: "pinned", Prompt: "First fixture input"}
	reply, err := runRexyTurn(context.Background(), rexyFixtureBinary(t), turn, func(delta string) {
		deltas = append(deltas, delta)
	})
	if err != nil || reply.ID != "reply-stream" || !slices.Equal(deltas, []string{"First ", "canonical reply."}) {
		t.Fatalf("reply = %#v, deltas = %q, err = %v", reply, deltas, err)
	}
}

func TestRexySidecarRejectsInvalidTerminalStreams(t *testing.T) {
	binary := rexyFixtureBinary(t)
	for _, scenario := range []struct{ prompt, want string }{
		{"malformed", "invalid Rexy event stream"},
		{"mismatch", "does not match"},
		{"late", "invalid Rexy event stream"},
		{"nonzero", "exit status 3"},
		{"missing", "without a reply"},
	} {
		t.Run(scenario.prompt, func(t *testing.T) {
			turn := rexyTurn{Invocation: scenario.prompt, Prompt: scenario.prompt}
			reply, err := runRexyTurn(context.Background(), binary, turn, nil)
			if err == nil || !strings.Contains(err.Error(), scenario.want) || reply.Kind != "" {
				t.Fatalf("reply = %#v, err = %v, want %q", reply, err, scenario.want)
			}
		})
	}
}

func TestRexySidecarCancellationReapsProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var pid int
	turn := rexyTurn{Invocation: "cancel", Prompt: "cancel"}
	_, err := runRexyTurn(ctx, rexyFixtureBinary(t), turn, func(delta string) {
		pid, _ = strconv.Atoi(delta)
		cancel()
	})
	if pid <= 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("pid = %d, err = %v", pid, err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("sidecar process not reaped: %v", err)
	}
}
