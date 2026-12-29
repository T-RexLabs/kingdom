package opencode

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeModel is a deterministic OpenAI-compatible endpoint. The last user text
// chooses the reply: TEXT:<word>, WRITE:<file>, SLEEP:<seconds>, FINISH:<reason>,
// TOOLS64:<script from fakeToolScript>, REJECT:<code>[:<status>] (an HTTP error,
// 400 by default, with that provider error code).
type fakeModel struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  []fakeModelCall
}

type fakeModelCall struct {
	Tools []string
	// Definitions holds what the model was told about each tool.
	Definitions map[string]fakeToolDefinition
	System      []string
	LastUser    string
	// ToolResults holds the content of every tool result the model was shown.
	ToolResults []string
	// Text is everything the model was shown, whatever its role.
	Text string
	// Images are the images the model was shown, as data URLs.
	Images   []string
	Messages int
}

type fakeToolDefinition struct {
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

var (
	fakeText           = regexp.MustCompile(`TEXT:(\S+)`)
	fakeWrite          = regexp.MustCompile(`WRITE:(\S+)`)
	fakeSleep          = regexp.MustCompile(`SLEEP:(\d+)`)
	fakePauseAfterTool = regexp.MustCompile(`PAUSE_AFTER_TOOL:(\d+)`)
	fakeFinish         = regexp.MustCompile(`FINISH:(\S+)`)
	fakeShell          = regexp.MustCompile(`SHELL64:(\S+)`)
	fakeWorkdir        = regexp.MustCompile(`WORKDIR:(\S+)`)
	fakeTool           = regexp.MustCompile(`TOOL:(\w+)`)
	fakeSearch         = regexp.MustCompile(`SEARCH:(glob|grep)`)
	fakeRead           = regexp.MustCompile(`READ:(\S+)`)
	fakeTools          = regexp.MustCompile(`TOOLS64:(\S+)`)
	fakeTurns          = regexp.MustCompile(`TURNS64:(\S+)`)
	fakeReject         = regexp.MustCompile(`REJECT:(\w+)(?::(\d{3}))?`)
)

// fakeToolCall is one scripted call. All calls of a script go into one message.
type fakeToolCall struct {
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

func fakeToolScript(calls ...fakeToolCall) string {
	raw, _ := json.Marshal(calls)
	return "TOOLS64:" + base64.StdEncoding.EncodeToString(raw)
}

// fakeTurnScript scripts one message of tool calls per turn: each turn starts
// after the previous turn's results arrive.
func fakeTurnScript(turns ...[]fakeToolCall) string {
	raw, _ := json.Marshal(turns)
	return "TURNS64:" + base64.StdEncoding.EncodeToString(raw)
}

func newFakeModel(t *testing.T) *fakeModel {
	t.Helper()
	m := &fakeModel{}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.server.Close)
	return m
}

func (m *fakeModel) URL() string { return m.server.URL + "/v1" }

func (m *fakeModel) Calls() []fakeModelCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]fakeModelCall(nil), m.calls...)
}

func fakeMessageText(message map[string]any) string {
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		var parts []string
		for _, part := range content {
			if object, ok := part.(map[string]any); ok {
				if text, ok := object["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// fakeMessageImages returns the image parts of a message, as OpenAI-style
// image_url data URLs.
func fakeMessageImages(message map[string]any) []string {
	parts, _ := message["content"].([]any)
	var images []string
	for _, part := range parts {
		object, _ := part.(map[string]any)
		if object["type"] != "image_url" {
			continue
		}
		if image, ok := object["image_url"].(map[string]any); ok {
			if url, ok := image["url"].(string); ok {
				images = append(images, url)
			}
		}
	}
	return images
}

func (m *fakeModel) serve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []map[string]any `json:"messages"`
		Tools    []struct {
			Function struct {
				Name string `json:"name"`
				fakeToolDefinition
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	call := fakeModelCall{Messages: len(body.Messages), Definitions: map[string]fakeToolDefinition{}}
	for _, tool := range body.Tools {
		call.Tools = append(call.Tools, tool.Function.Name)
		call.Definitions[tool.Function.Name] = tool.Function.fakeToolDefinition
	}
	toolResults := map[string]bool{}
	turn := 0
	for _, message := range body.Messages {
		if _, calls := message["tool_calls"]; calls && message["role"] == "assistant" {
			turn++
		}
		call.Text += fakeMessageText(message) + "\n"
		call.Images = append(call.Images, fakeMessageImages(message)...)
		switch message["role"] {
		case "system":
			call.System = append(call.System, fakeMessageText(message))
		case "user":
			call.LastUser = fakeMessageText(message)
		case "tool":
			call.ToolResults = append(call.ToolResults, fakeMessageText(message))
			if id, ok := message["tool_call_id"].(string); ok {
				toolResults[id] = true
			}
		}
	}
	m.mu.Lock()
	m.calls = append(m.calls, call)
	m.mu.Unlock()

	sleep := fakeSleep.FindStringSubmatch(call.LastUser)
	if len(toolResults) > 0 {
		sleep = fakePauseAfterTool.FindStringSubmatch(call.LastUser)
	}
	if sleep != nil {
		var seconds int
		fmt.Sscan(sleep[1], &seconds)
		select {
		case <-time.After(time.Duration(seconds) * time.Second):
		case <-r.Context().Done():
			return
		}
	}
	if reject := fakeReject.FindStringSubmatch(call.LastUser); reject != nil {
		status := http.StatusBadRequest
		if reject[2] != "" {
			fmt.Sscan(reject[2], &status)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "Request rejected: " + reject[1], "type": "invalid_request_error", "code": reject[1]}})
		return
	}
	var chunks []map[string]any
	var turns [][]fakeToolCall
	if script := fakeTurns.FindStringSubmatch(call.LastUser); script != nil {
		raw, _ := base64.StdEncoding.DecodeString(script[1])
		_ = json.Unmarshal(raw, &turns)
	}
	if turn < len(turns) {
		var toolCalls []any
		for i, tool := range turns[turn] {
			arguments, _ := json.Marshal(tool.Input)
			toolCalls = append(toolCalls, map[string]any{"index": i, "id": fmt.Sprintf("turn%d_call%d", turn, i), "type": "function", "function": map[string]any{"name": tool.Name, "arguments": string(arguments)}})
		}
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": toolCalls}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else if script := fakeTools.FindStringSubmatch(call.LastUser); script != nil && len(toolResults) == 0 {
		raw, _ := base64.StdEncoding.DecodeString(script[1])
		var scripted []fakeToolCall
		_ = json.Unmarshal(raw, &scripted)
		var toolCalls []any
		for i, tool := range scripted {
			arguments, _ := json.Marshal(tool.Input)
			toolCalls = append(toolCalls, map[string]any{"index": i, "id": fmt.Sprintf("call_%d", i), "type": "function", "function": map[string]any{"name": tool.Name, "arguments": string(arguments)}})
		}
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": toolCalls}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else if write := fakeWrite.FindStringSubmatch(call.LastUser); write != nil && !toolResults["call_write"] {
		arguments, _ := json.Marshal(map[string]string{"path": write[1], "content": "hello\n"})
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_write", "type": "function", "function": map[string]any{"name": "write", "arguments": string(arguments)}}}}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else if read := fakeRead.FindStringSubmatch(call.LastUser); read != nil && !toolResults["call_read"] {
		arguments, _ := json.Marshal(map[string]string{"path": read[1]})
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_read", "type": "function", "function": map[string]any{"name": "read", "arguments": string(arguments)}}}}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else if search := fakeSearch.FindStringSubmatch(call.LastUser); search != nil && !toolResults["call_search"] {
		input := map[string]string{"pattern": "**/*.txt"}
		if search[1] == "grep" {
			input["pattern"] = "search-needle"
		}
		arguments, _ := json.Marshal(input)
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_search", "type": "function", "function": map[string]any{"name": search[1], "arguments": string(arguments)}}}}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else if tool := fakeTool.FindStringSubmatch(call.LastUser); tool != nil && !toolResults["call_other"] {
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_other", "type": "function", "function": map[string]any{"name": tool[1], "arguments": `{"directory":"/nonexistent-worktree"}`}}}}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else if shell := fakeShell.FindStringSubmatch(call.LastUser); shell != nil && !toolResults["call_shell"] {
		command, _ := base64.StdEncoding.DecodeString(shell[1])
		input := map[string]any{"command": string(command), "timeout": 20000, "description": "fixture command"}
		if workdir := fakeWorkdir.FindStringSubmatch(call.LastUser); workdir != nil {
			input["workdir"] = workdir[1]
		}
		arguments, _ := json.Marshal(input)
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_shell", "type": "function", "function": map[string]any{"name": "shell", "arguments": string(arguments)}}}}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}},
		}
	} else {
		reply := "OK"
		if text := fakeText.FindStringSubmatch(call.LastUser); text != nil {
			reply = text[1]
		} else if len(toolResults) > 0 {
			reply = "DONE"
		}
		finish := "stop"
		if f := fakeFinish.FindStringSubmatch(call.LastUser); f != nil {
			finish = f[1]
		}
		chunks = []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": reply}}}},
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}},
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, chunk := range chunks {
		raw, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}
