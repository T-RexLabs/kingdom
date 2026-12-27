package rexy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// ManagedClient owns a single private Rexy process. Every RPC is short.
// Provider inference runs independently, so a tool callback never holds the pipe.
type ManagedClient struct {
	cmd        *exec.Cmd
	input      io.WriteCloser
	done       chan struct{}
	responses  chan rpcReply
	gate       chan struct{}
	next       uint64
	active     sync.Map
	mu         sync.Mutex
	drafts     map[string]string
	generation string
	connection string
	backend    string
	effort     string
}

type rpcReply struct {
	JSONRPC string
	ID      uint64
	Method  string
	Params  struct {
		Session string
		Draft   *string
	}
	Result json.RawMessage
	Error  *struct{ Message string }
}

func StartManaged(ctx context.Context, binary, state, backend, account, effort string) (*ManagedClient, error) {
	if !filepath.IsAbs(binary) || !filepath.IsAbs(state) || (backend != "chatgpt" && backend != "openai" && backend != "offline") {
		return nil, fmt.Errorf("invalid managed Rexy launch")
	}
	if account == "" {
		account = "default"
	}
	cmd := exec.Command(binary, "managed", "--integration", "kingdom", "--state-dir", state, "--provider", backend, "--account", account)
	cmd.Dir = filepath.Dir(binary)
	cmd.Env = []string{}
	for _, name := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "SystemRoot", "XDG_STATE_HOME", "XDG_DATA_HOME", "TMPDIR"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	if backend == "openai" {
		key := os.Getenv("OPENAI_API_KEY")
		if key == "" {
			return nil, fmt.Errorf("managed OpenAI requires OPENAI_API_KEY")
		}
		cmd.Env = append(cmd.Env, "OPENAI_API_KEY="+key)
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		stdout.Close()
		return nil, err
	}
	c := &ManagedClient{cmd: cmd, input: input, gate: make(chan struct{}, 1), done: make(chan struct{}), responses: make(chan rpcReply, 1), drafts: make(map[string]string), backend: backend, effort: effort}
	go c.read(stdout)
	var hello struct {
		Version                int
		Generation, Connection string
		Features               []string
	}
	if err = c.call(ctx, "initialize", map[string]any{"version": 1}, &hello); err != nil || hello.Version != 1 || hello.Generation == "" || hello.Connection == "" {
		_ = c.Close()
		return nil, errors.Join(fmt.Errorf("managed Rexy v1 unavailable for %s", backend), err)
	}
	for _, feature := range []string{"external_tools", "events", "chunks", "checkpoint", "progress"} {
		if !slices.Contains(hello.Features, feature) {
			_ = c.Close()
			return nil, fmt.Errorf("managed Rexy missing %s", feature)
		}
	}
	c.generation = hello.Generation
	c.connection = hello.Connection
	return c, nil
}

func (c *ManagedClient) read(stdout io.Reader) {
	defer close(c.done)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	for scanner.Scan() {
		var response rpcReply
		if json.Unmarshal(scanner.Bytes(), &response) != nil || response.JSONRPC != "2.0" {
			_ = c.cmd.Process.Kill()
			return
		}
		if response.Method == "managed.progress" {
			if response.Params.Draft != nil {
				c.mu.Lock()
				c.drafts[response.Params.Session] = *response.Params.Draft
				c.mu.Unlock()
			}
			continue
		}
		select {
		case c.responses <- response:
		default:
			_ = c.cmd.Process.Kill()
			return
		}
	}
	if scanner.Err() != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *ManagedClient) Close() error {
	_ = c.input.Close()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
	}
	return c.cmd.Wait()
}

func (c *ManagedClient) call(ctx context.Context, method string, params, output any) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.gate }()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.next++
	line, err := json.Marshal(map[string]any{"id": c.next, "jsonrpc": "2.0", "method": "managed." + method, "params": params})
	if err != nil {
		return err
	}
	if len(line) >= 4<<20 {
		return fmt.Errorf("managed Rexy frame too large")
	}
	// Once submitted, consume this response even if the caller is cancelled.
	// A broken stream cannot be reused by an unrelated invocation.
	timer := time.AfterFunc(35*time.Second, func() { _ = c.cmd.Process.Kill() })
	defer timer.Stop()
	if _, err = c.input.Write(append(line, '\n')); err != nil {
		return err
	}
	select {
	case <-c.done:
		return fmt.Errorf("managed Rexy process stopped")
	case response := <-c.responses:
		if response.ID != c.next {
			_ = c.cmd.Process.Kill()
			return fmt.Errorf("managed Rexy response identity conflict")
		}
		if response.Error != nil {
			return fmt.Errorf("managed Rexy %s: %s", method, response.Error.Message)
		}
		if output == nil {
			return nil
		}
		return json.Unmarshal(response.Result, output)
	}
}

// RequireModel checks the pinned model before Kingdom advertises it.
func (c *ManagedClient) RequireModel(ctx context.Context, model string) error {
	var catalog struct {
		Models []struct {
			ID      string
			Efforts []string `json:"reasoning_efforts"`
		}
	}
	if err := c.call(ctx, "models", struct{}{}, &catalog); err != nil {
		return err
	}
	for _, m := range catalog.Models {
		if m.ID == model && (c.effort == "" || slices.Contains(m.Efforts, c.effort)) {
			return nil
		}
	}
	return fmt.Errorf("managed Rexy connection does not advertise the configured model and effort")
}
