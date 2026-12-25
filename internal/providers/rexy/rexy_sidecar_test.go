package rexy

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"kingdom/internal/providers/rexy/rexytest"
)

func TestRexyFixtureProcess(t *testing.T) {
	rexytest.RunFixtureProcess(t)
}

func TestRexySidecarStreamsDeltas(t *testing.T) {
	var deltas []string
	turn := rexyTurn{Invocation: "stream", Model: "fixture-model", System: "pinned", Prompt: "First fixture input"}
	reply, err := runRexyTurn(context.Background(), rexytest.Binary(t), turn, func(delta string) {
		deltas = append(deltas, delta)
	})
	if err != nil || reply.ID != "reply-stream" || !slices.Equal(deltas, []string{"First ", "canonical reply."}) {
		t.Fatalf("reply = %#v, deltas = %q, err = %v", reply, deltas, err)
	}
}

func TestRexySidecarRejectsInvalidTerminalStreams(t *testing.T) {
	binary := rexytest.Binary(t)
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
	_, err := runRexyTurn(ctx, rexytest.Binary(t), turn, func(delta string) {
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
