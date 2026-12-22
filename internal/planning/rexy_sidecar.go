package planning

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"kingdom/internal/providers/provider"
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

func rexyTurnInput(ctx context.Context, req provider.ExecuteRequest, model string) (rexyTurn, error) {
	prompt, err := req.OpenPrompt(ctx)
	if err != nil {
		return rexyTurn{}, err
	}
	defer prompt.Close()
	const limit = 8 << 20
	text, err := io.ReadAll(io.LimitReader(prompt, limit+1))
	if err != nil {
		return rexyTurn{}, err
	}
	if len(text) > limit {
		return rexyTurn{}, fmt.Errorf("Rexy planning prompt exceeds %d bytes", limit)
	}
	return rexyTurn{Invocation: req.InvocationID, Model: model, System: req.System, Prompt: string(text)}, nil
}

func runRexyTurn(ctx context.Context, binary string, turn rexyTurn, progress func(string)) (rexyEvent, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	input, err := json.Marshal(turn)
	if err != nil {
		return rexyEvent{}, err
	}
	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = "/"
	cmd.Env = []string{"HARNESS_OPENAI_API_KEY=" + os.Getenv("HARNESS_OPENAI_API_KEY")}
	cmd.Stdin = bytes.NewReader(input)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return rexyEvent{}, err
	}
	if err := cmd.Start(); err != nil {
		stdout.Close()
		return rexyEvent{}, err
	}
	reply, readErr := readRexyEvents(stdout, turn.Invocation, progress)
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return rexyEvent{}, ctx.Err()
	}
	if readErr != nil {
		return rexyEvent{}, readErr
	}
	if waitErr != nil {
		return rexyEvent{}, fmt.Errorf("Rexy planning sidecar failed: %w", waitErr)
	}
	if reply.Kind == "" {
		return rexyEvent{}, fmt.Errorf("Rexy planning sidecar exited without a reply")
	}
	return reply, nil
}

func readRexyEvents(source io.Reader, invocation string, progress func(string)) (rexyEvent, error) {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var reply rexyEvent
	var draft string
	for scanner.Scan() {
		var event rexyEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil || reply.Kind != "" {
			return rexyEvent{}, fmt.Errorf("invalid Rexy event stream")
		}
		switch event.Kind {
		case "draft":
			delta, err := rexyDraftDelta(draft, event.Text)
			if err != nil {
				return rexyEvent{}, err
			}
			draft = event.Text
			if progress != nil && delta != "" {
				progress(delta)
			}
		case "reply":
			if event.Invocation != invocation || strings.TrimSpace(event.ID) == "" || strings.TrimSpace(event.Text) == "" {
				return rexyEvent{}, fmt.Errorf("Rexy reply does not match the bound planning turn")
			}
			reply = event
		default:
			return rexyEvent{}, fmt.Errorf("unexpected Rexy planning event")
		}
	}
	return reply, scanner.Err()
}
