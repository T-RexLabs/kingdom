package opencode

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/captures"
	"kingdom/internal/core/agenttools"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/runlook"
	"kingdom/internal/testutil"
)

func newTestGateway(t *testing.T, bound *boundRun) *gateway {
	t.Helper()
	g, err := newGateway(bound.authority, newCommandBridge(bound.authority, nil, nil, commandSandboxConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.close(context.Background()) })
	return g
}

func (g *gateway) post(t *testing.T, route, token string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, g.url()+route, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result map[string]any
	_ = json.NewDecoder(response.Body).Decode(&result)
	return response.StatusCode, result
}

func admission(bound *boundRun, callID string) map[string]any {
	return map[string]any{"identity": bound.identity, "messageID": "msg_assistant", "callID": callID, "tool": "write", "input": map[string]any{"path": "a.txt", "content": "x"}, "paths": []string{"a.txt"}}
}

func TestGatewayRequiresTheServiceCredential(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	for name, token := range map[string]string{"missing": "", "wrong": "not-the-token"} {
		t.Run(name, func(t *testing.T) {
			status, _ := g.post(t, "/v1/tool/admit", token, admission(bound, "call-1"))
			if status != http.StatusForbidden {
				t.Fatalf("status %d", status)
			}
		})
	}
	var grants int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("an unauthenticated call created a grant: %d %v", grants, err)
	}
	request, _ := http.NewRequest(http.MethodGet, g.url()+"/v1/tool/admit", nil)
	request.Header.Set("Authorization", "Bearer "+g.token)
	if response, err := http.DefaultClient.Do(request); err != nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("a non-POST request was served: %v %v", response, err)
	}
}

func TestGatewayAdmitsOnceAndReportsReceipts(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	status, grant := g.post(t, "/v1/tool/admit", g.token, admission(bound, "call-1"))
	if status != http.StatusOK || grant["execute"] != true {
		t.Fatalf("first admission %d %v", status, grant)
	}
	if status, replay := g.post(t, "/v1/tool/admit", g.token, admission(bound, "call-1")); status != http.StatusOK || replay["execute"] != false || replay["grantID"] != grant["grantID"] {
		t.Fatalf("a replay must not execute again: %d %v", status, replay)
	}
	receipt := map[string]any{"identity": bound.identity, "grantID": grant["grantID"], "identityDigest": grant["identityDigest"], "outcome": "completed", "started": true}
	if status, result := g.post(t, "/v1/tool/finish", g.token, receipt); status != http.StatusOK || result["acknowledged"] != true {
		t.Fatalf("receipt %d %v", status, result)
	}
	foreign := bound.identity
	foreign.RequestID = "msg_other"
	receipt["identity"] = foreign
	if status, _ := g.post(t, "/v1/tool/finish", g.token, receipt); status != http.StatusConflict {
		t.Fatalf("a receipt for another request identity was accepted: %d", status)
	}
}

// A search names no files: it is admitted without paths, and a call that
// names some is refused, as is a file tool's call that names none.
func TestGatewayAdmitsSearchWithoutPaths(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	search := map[string]any{"identity": bound.identity, "messageID": "msg_assistant", "callID": "search-1", "tool": "websearch", "input": map[string]any{"query": "sqlite wal"}}
	if status, grant := g.post(t, "/v1/tool/admit", g.token, search); status != http.StatusOK || grant["execute"] != true {
		t.Fatalf("search admission %d %v", status, grant)
	}
	search["callID"], search["paths"] = "search-2", []string{"."}
	if status, _ := g.post(t, "/v1/tool/admit", g.token, search); status != http.StatusConflict {
		t.Fatalf("a search that names paths was admitted: %d", status)
	}
	write := admission(bound, "write-1")
	delete(write, "paths")
	if status, _ := g.post(t, "/v1/tool/admit", g.token, write); status != http.StatusConflict {
		t.Fatalf("a file tool without paths was admitted: %d", status)
	}
	page := map[string]any{"identity": bound.identity, "messageID": "msg_assistant", "callID": "page-1", "tool": "page_read", "input": map[string]any{}}
	if status, _ := g.post(t, "/v1/tool/admit", g.token, page); status != http.StatusConflict {
		t.Fatalf("a tool Kingdom runs was granted for OpenCode to run: %d", status)
	}
}

func TestGatewayRefusesWorkOutsideTheBoundRequest(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	foreign := admission(bound, "call-1")
	identity := bound.identity
	identity.ProfileID = "kd_other"
	foreign["identity"] = identity
	if status, _ := g.post(t, "/v1/tool/admit", g.token, foreign); status != http.StatusConflict {
		t.Fatalf("an unknown profile was admitted: %d", status)
	}
	unknown := admission(bound, "call-1")
	unknown["surprise"] = true
	if status, _ := g.post(t, "/v1/tool/admit", g.token, unknown); status != http.StatusConflict {
		t.Fatalf("an unknown field was accepted: %d", status)
	}
	if err := bound.authority.CloseAdmission(context.Background(), bound.identity); err != nil {
		t.Fatal(err)
	}
	if status, _ := g.post(t, "/v1/tool/admit", g.token, admission(bound, "call-2")); status != http.StatusConflict {
		t.Fatalf("a tool was admitted after admission closed: %d", status)
	}
}

func TestRecoverReceiptsDeliversPersistedReceiptsOnce(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	ctx := context.Background()
	grant, err := bound.authority.AdmitTool(ctx, providerrequest.ToolCall{Identity: bound.identity, MessageID: "msg_assistant", CallID: "call-1", Tool: "write", Input: json.RawMessage(`{"path":"a.txt"}`)})
	if err != nil {
		t.Fatal(err)
	}
	started := true
	outbox := t.TempDir()
	receipt := toolReceipt{Identity: bound.identity, GrantID: grant.ID, IdentityDigest: grant.Digest, Outcome: "completed", Started: &started}
	raw, _ := json.Marshal(receipt)
	path := filepath.Join(outbox, grant.ID+".json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverReceipts(ctx, outbox, bound.authority, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a delivered receipt stayed in the outbox: %v", err)
	}
	var open int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE outcome IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("recovered receipt did not close the grant: %d %v", open, err)
	}
	// A receipt the plugin already delivered is acknowledged again harmlessly.
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverReceipts(ctx, outbox, bound.authority, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverReceiptsKeepsReceiptsItCannotDeliver(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	outbox := t.TempDir()
	started := true
	unknown, _ := json.Marshal(toolReceipt{Identity: bound.identity, GrantID: "grant_unknown", IdentityDigest: "digest", Outcome: "completed", Started: &started})
	for name, content := range map[string][]byte{"unknown.json": unknown, "garbage.json": []byte("{")} {
		if err := os.WriteFile(filepath.Join(outbox, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := recoverReceipts(context.Background(), outbox, bound.authority, nil); err == nil {
		t.Fatal("undeliverable receipts must be reported")
	}
	for _, name := range []string{"unknown.json", "garbage.json"} {
		if _, err := os.Stat(filepath.Join(outbox, name)); err != nil {
			t.Fatalf("%s was discarded: %v", name, err)
		}
	}
}

func TestPluginIsInstalledAsALocalPackageAndIsTheOnlyPlugin(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	runtimeRoot := filepath.Join(root, "runtime")
	directory := filepath.Join(runtimeRoot, "plugin")
	for range 2 {
		if err := installPlugin(directory); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"index.js", "package.json"} {
		if _, err := os.Stat(filepath.Join(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	env, err := serviceEnvironment([]string{"XDG_CONFIG_HOME=" + root, `OPENCODE_CONFIG_CONTENT={"plugins":["/user/plugin"],"providers":{}}`}, root, runtimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Plugins   []string        `json:"plugins"`
		Formatter bool            `json:"formatter"`
		Providers json.RawMessage `json:"providers"`
	}
	if err := json.Unmarshal([]byte(serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")), &config); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(config.Plugins, []string{directory}) || config.Formatter || string(config.Providers) != "{}" {
		t.Fatalf("effective configuration %#v", config)
	}
}

func TestRecoverReceiptsForOneRequestIgnoresAnotherRequestsReceipts(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	outbox := t.TempDir()
	started := true
	stranger := bound.identity
	stranger.RequestID = "msg_stranger"
	raw, _ := json.Marshal(toolReceipt{Identity: stranger, GrantID: "grant_unknown", IdentityDigest: "digest", Outcome: "completed", Started: &started})
	if err := os.WriteFile(filepath.Join(outbox, "stranger.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverReceipts(context.Background(), outbox, bound.authority, &bound.identity); err != nil {
		t.Fatalf("an unrelated undeliverable receipt blocked this request: %v", err)
	}
}

// A call that outlasts the heartbeat keeps its connection busy with newlines,
// and its body is still one JSON value, a refusal included.
func TestGatewayHeartbeatKeepsALongCallAlive(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	g.heartbeat = 20 * time.Millisecond
	for _, tc := range []struct {
		name       string
		wait       time.Duration
		err        error
		status     int
		heartbeats bool
		want       string
	}{
		{name: "quick answer", status: http.StatusOK, want: `{"ok":true}`},
		{name: "quick refusal", err: errors.New("refused"), status: http.StatusConflict, want: `{"error":"refused"}`},
		{name: "long answer", wait: 200 * time.Millisecond, status: http.StatusOK, heartbeats: true, want: `{"ok":true}`},
		{name: "long refusal", wait: 200 * time.Millisecond, err: errors.New("refused"), status: http.StatusOK, heartbeats: true, want: `{"error":"refused"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(g.handle(func(context.Context, json.RawMessage) (any, error) {
				time.Sleep(tc.wait)
				if tc.err != nil {
					return nil, tc.err
				}
				return map[string]bool{"ok": true}, nil
			}))
			defer server.Close()
			request, _ := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("{}"))
			request.Header.Set("Authorization", "Bearer "+g.token)
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, _ := io.ReadAll(response.Body)
			value := strings.TrimLeft(string(body), "\n")
			if response.StatusCode != tc.status || strings.TrimSpace(value) != tc.want || (len(value) < len(body)) != tc.heartbeats {
				t.Fatalf("status %d body %q", response.StatusCode, body)
			}
		})
	}
}

func showcasePublish(bound *boundRun, callID, title string) map[string]any {
	return map[string]any{"identity": bound.identity, "messageID": "msg_assistant", "callID": callID, "input": map[string]any{"title": title, "html": "<p>Hi</p>"}}
}

// A showcase is published in the call that admits it, and the agent is told
// which version it made. A refusal reaches the agent as the tool's failure.
func TestGatewayPublishesShowcases(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	status, result := g.post(t, "/v1/showcase/publish", g.token, showcasePublish(bound, "call-1", "Mockup"))
	if status != http.StatusOK || result["text"] != `Published "Mockup" as version 1.` {
		t.Fatalf("publish %d %v", status, result)
	}
	if status, replay := g.post(t, "/v1/showcase/publish", g.token, showcasePublish(bound, "call-1", "Mockup")); status != http.StatusOK || replay["text"] != result["text"] {
		t.Fatalf("replay %d %v", status, replay)
	}
	if status, second := g.post(t, "/v1/showcase/publish", g.token, showcasePublish(bound, "call-2", "Mockup")); status != http.StatusOK || second["text"] != `Published "Mockup" as version 2.` {
		t.Fatalf("second publish %d %v", status, second)
	}
	status, refused := g.post(t, "/v1/showcase/publish", g.token, showcasePublish(bound, "call-3", " "))
	if status != http.StatusConflict || refused["error"] != "the showcase title must be 1 to 120 characters" {
		t.Fatalf("empty title %d %v", status, refused)
	}
	if status, _ := g.post(t, "/v1/showcase/publish", "", showcasePublish(bound, "call-4", "Mockup")); status != http.StatusForbidden {
		t.Fatalf("unauthenticated publish %d", status)
	}
	extra := showcasePublish(bound, "call-5", "Mockup")
	extra["tool"] = "showcase_publish"
	if status, _ := g.post(t, "/v1/showcase/publish", g.token, extra); status != http.StatusConflict {
		t.Fatalf("a publish with unknown fields was served: %d", status)
	}
	var versions int
	if err := bound.db.QueryRow(`SELECT count(*) FROM showcase_versions`).Scan(&versions); err != nil || versions != 2 {
		t.Fatalf("%d versions (%v), want 2", versions, err)
	}
}

// A tool Kingdom runs is never granted as if OpenCode ran it.
func TestGatewayGrantsOnlyOpenCodeToolsForOpenCodeToRun(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	call := admission(bound, "call-1")
	call["tool"], call["input"] = "showcase_publish", map[string]any{"title": "Mockup", "html": "<p>Hi</p>"}
	for _, paths := range [][]string{{"a.txt"}, {}} {
		call["paths"] = paths
		if status, result := g.post(t, "/v1/tool/admit", g.token, call); status != http.StatusConflict {
			t.Fatalf("showcase_publish with paths %v was granted for OpenCode to run: %d %v", paths, status, result)
		}
	}
}

type fakePages struct {
	calls  []agentbrowser.Call
	err    error
	result agentbrowser.Result
}

func (p *fakePages) Act(_ context.Context, call agentbrowser.Call) (agentbrowser.Result, error) {
	p.calls = append(p.calls, call)
	if p.err != nil {
		return agentbrowser.Result{}, p.err
	}
	if p.result.Text != "" {
		return p.result, nil
	}
	return agentbrowser.Result{Text: "Page: the run's app at /."}, nil
}

func pageCallBody(bound *boundRun, callID, tool string) map[string]any {
	return toolCallBody(bound, callID, tool, map[string]any{})
}

func toolCallBody(bound *boundRun, callID, tool string, input map[string]any) map[string]any {
	return map[string]any{"identity": bound.identity, "messageID": "msg_assistant", "callID": callID, "tool": tool, "input": input}
}

// fakeRuns stands in for the planner's look at the project's run "run".
type fakeRuns struct{ listed int }

func (r *fakeRuns) List(context.Context) (string, error) {
	r.listed++
	return "The project's runs, newest first:", nil
}

func (r *fakeRuns) Screenshot(_ context.Context, captureID string) (string, []byte, error) {
	if captureID != "cap_1" {
		return "", nil, errors.New("the project has no screenshot")
	}
	return "Screenshot cap_1 of run run.", []byte("jpeg of cap_1"), nil
}

func (r *fakeRuns) RecordView(ctx context.Context, tx *sql.Tx, sessionID, runID string, now time.Time) error {
	return runlook.New(nil, nil).RecordView(ctx, tx, sessionID, runID, now)
}

func (r *fakeRuns) Exists(_ context.Context, runID string) error {
	if runID != "run" {
		return errors.New("the project has no run with that ID; run_list lists them")
	}
	return nil
}

func grantOutcome(t *testing.T, bound *boundRun, callID string) string {
	t.Helper()
	var outcome sql.NullString
	if err := bound.db.QueryRow(`SELECT outcome FROM provider_tool_grants WHERE call_id=?`, callID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	return outcome.String
}

// A page call is granted before the browser acts, in the attempt's own tab,
// and receipted with how it ended. A replay is never run again, and only page
// tools go this way.
func TestGatewayRunsPageCallsInTheAttemptsBrowser(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	if status, refused := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-0", agenttools.PageOpen)); status != http.StatusConflict || refused["error"] != "page tools are not available" {
		t.Fatalf("page call without a browser: %d %v", status, refused)
	}
	pages := &fakePages{}
	g.servePages(pages, &fakeRuns{})
	status, result := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-1", agenttools.PageOpen))
	if status != http.StatusOK || result["text"] != "Page: the run's app at /." {
		t.Fatalf("page call %d %v", status, result)
	}
	if len(pages.calls) != 1 || pages.calls[0].Scope != agentbrowser.RunScope("run") || pages.calls[0].Owner != (agentbrowser.Owner{Kind: agentbrowser.OwnerAttempt, ID: bound.attempt}) || pages.calls[0].Tool != agenttools.PageOpen {
		t.Fatalf("calls %+v", pages.calls)
	}
	if outcome := grantOutcome(t, bound, "call-1"); outcome != "completed" {
		t.Fatalf("receipt %q", outcome)
	}
	if status, replay := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-1", agenttools.PageOpen)); status != http.StatusConflict || len(pages.calls) != 1 {
		t.Fatalf("replay %d %v, %d calls", status, replay, len(pages.calls))
	}
	pages.err = errors.New("no page is open: open one with page_open first")
	if status, failed := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-2", agenttools.PageSnapshot)); status != http.StatusConflict || failed["error"] != pages.err.Error() {
		t.Fatalf("failed call %d %v", status, failed)
	}
	if outcome := grantOutcome(t, bound, "call-2"); outcome != "failed" {
		t.Fatalf("failed call's receipt %q", outcome)
	}
	for _, tool := range []string{agenttools.ShowcasePublish, agenttools.Shell, "write"} {
		if status, _ := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-"+tool, tool)); status != http.StatusConflict {
			t.Fatalf("%s through the page route: %d", tool, status)
		}
	}
	if len(pages.calls) != 2 {
		t.Fatalf("%d calls reached the browser", len(pages.calls))
	}
}

// A screenshot's capture is kept with its call's receipt, and the model is
// sent its image.
func TestGatewayKeepsAScreenshotWithItsReceipt(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	capture := []byte("\x89PNG fake capture")
	pages := &fakePages{result: agentbrowser.Result{
		Text: "Screenshot of the run's app at /.", Image: []byte("jpeg bytes"),
		Capture: &agentbrowser.Capture{RunID: "run", PNG: capture, Width: 1280, Height: 800, Address: "http://localhost:51182/"},
	}}
	g.servePages(pages, &fakeRuns{})
	status, result := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-shot", agenttools.PageScreenshot))
	if status != http.StatusOK || result["text"] != "Screenshot of the run's app at /." || result["image"] != base64.StdEncoding.EncodeToString([]byte("jpeg bytes")) {
		t.Fatalf("screenshot %d %v", status, result)
	}
	if outcome := grantOutcome(t, bound, "call-shot"); outcome != "completed" {
		t.Fatalf("receipt %q", outcome)
	}
	kept, err := captures.NewStore(bound.db).ForRun(context.Background(), "run")
	if err != nil || len(kept) != 1 || kept[0].CallID != "call-shot" || kept[0].Taker != (captures.Taker{AttemptID: bound.attempt}) || kept[0].Width != 1280 {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	_, image, err := captures.NewStore(bound.db).Image(context.Background(), kept[0].ID)
	if err != nil || !bytes.Equal(image, capture) {
		t.Fatalf("kept image %q, %v", image, err)
	}
	pages.err = errors.New("the element of e9 is not visible")
	if status, _ := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-failed", agenttools.PageScreenshot)); status != http.StatusConflict {
		t.Fatalf("failed screenshot %d", status)
	}
	if kept, _ := captures.NewStore(bound.db).ForRun(context.Background(), "run"); len(kept) != 1 {
		t.Fatalf("a failed screenshot was kept: %+v", kept)
	}
}

// A screenshot Kingdom can't keep fails its call: the receipt says so, no
// capture is left, and the agent is told why.
func TestGatewayFailsAScreenshotItCannotKeep(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	g.servePages(&fakePages{result: agentbrowser.Result{
		Text: "Screenshot of the run's app at /.", Image: []byte("jpeg bytes"),
		Capture: &agentbrowser.Capture{RunID: "run", Width: 1280, Height: 800, Address: "http://localhost:51182/"},
	}}, &fakeRuns{})
	status, result := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-empty", agenttools.PageScreenshot))
	if status != http.StatusConflict || !strings.Contains(fmt.Sprint(result["error"]), "keep the screenshot") {
		t.Fatalf("an unkeepable screenshot: %d %v", status, result)
	}
	if outcome := grantOutcome(t, bound, "call-empty"); outcome != "failed" {
		t.Fatalf("receipt %q", outcome)
	}
	if kept, _ := captures.NewStore(bound.db).ForRun(context.Background(), "run"); len(kept) != 0 {
		t.Fatalf("kept %+v", kept)
	}
	if status, replay := g.post(t, "/v1/page/invoke", g.token, pageCallBody(bound, "call-empty", agenttools.PageScreenshot)); status != http.StatusConflict || !strings.Contains(fmt.Sprint(replay["error"]), "take another") {
		t.Fatalf("a replayed screenshot: %d %v", status, replay)
	}
}

// The planner lists runs, opens a run's page in its own page of that run's
// browser, which the session then remembers, acts on that page with the page
// tools, and keeps its screenshots as its own. It cannot open a page without
// naming a run, and a run's agents cannot use the run tools.
func TestGatewayLetsThePlannerLookAtRuns(t *testing.T) {
	t.Parallel()
	planner := newBoundPlanner(t)
	g := newTestGateway(t, planner)
	pages, runs := &fakePages{}, &fakeRuns{}
	g.servePages(pages, runs)
	turn := agentbrowser.Owner{Kind: agentbrowser.OwnerPlanner, ID: "turn"}

	if status, result := g.post(t, "/v1/run/invoke", g.token, toolCallBody(planner, "call-list", agenttools.RunList, map[string]any{})); status != http.StatusOK || result["text"] != "The project's runs, newest first:" {
		t.Fatalf("run_list %d %v", status, result)
	}
	if status, result := g.post(t, "/v1/run/invoke", g.token, toolCallBody(planner, "call-open", agenttools.RunOpen, map[string]any{"run": "run", "path": "/about"})); status != http.StatusOK || result["text"] != "Page: the run's app at /." {
		t.Fatalf("run_open %d %v", status, result)
	}
	if len(pages.calls) != 1 || pages.calls[0].Owner != turn || pages.calls[0].Scope != agentbrowser.RunScope("run") || pages.calls[0].Tool != agenttools.PageOpen || string(pages.calls[0].Input) != `{"path":"/about"}` {
		t.Fatalf("browser calls %+v", pages.calls)
	}
	if views, err := runlook.Views(context.Background(), planner.db, "session"); err != nil || len(views) != 1 || views[0].RunID != "run" {
		t.Fatalf("the session's views %+v, %v", views, err)
	}
	if status, _ := g.post(t, "/v1/page/invoke", g.token, pageCallBody(planner, "call-snap", agenttools.PageSnapshot)); status != http.StatusOK || pages.calls[1].Owner != turn || pages.calls[1].Scope != (agentbrowser.Scope{}) {
		t.Fatalf("page_snapshot %d, calls %+v", status, pages.calls)
	}
	pages.result = agentbrowser.Result{Text: "Screenshot.", Image: []byte("jpeg"), Capture: &agentbrowser.Capture{RunID: "run", PNG: []byte("\x89PNG planner"), Width: 390, Height: 844, Address: "http://localhost:51182/about"}}
	if status, _ := g.post(t, "/v1/page/invoke", g.token, pageCallBody(planner, "call-shot", agenttools.PageScreenshot)); status != http.StatusOK {
		t.Fatalf("page_screenshot %d", status)
	}
	kept, err := captures.NewStore(planner.db).ForPlanningSession(context.Background(), "session")
	if err != nil || len(kept) != 1 || kept[0].RunID != "run" || kept[0].Taker != (captures.Taker{PlanningSessionID: "session", PlanningOperationID: "turn"}) {
		t.Fatalf("the planner's screenshots %+v, %v", kept, err)
	}
	status, result := g.post(t, "/v1/run/invoke", g.token, toolCallBody(planner, "call-view", agenttools.ScreenshotView, map[string]any{"screenshot": "cap_1"}))
	if status != http.StatusOK || result["text"] != "Screenshot cap_1 of run run." || result["image"] != base64.StdEncoding.EncodeToString([]byte("jpeg of cap_1")) {
		t.Fatalf("screenshot_view %d %v", status, result)
	}

	calls := len(pages.calls)
	for _, refused := range []struct {
		route, callID, tool string
		input               map[string]any
		reason              string
	}{
		{"/v1/run/invoke", "call-norun", agenttools.RunOpen, map[string]any{"path": "/"}, "give run"},
		{"/v1/run/invoke", "call-badrun", agenttools.RunOpen, map[string]any{"run": "run_other"}, "no run with that ID"},
	} {
		status, result := g.post(t, refused.route, g.token, toolCallBody(planner, refused.callID, refused.tool, refused.input))
		if status != http.StatusConflict || !strings.Contains(fmt.Sprint(result["error"]), refused.reason) {
			t.Fatalf("%s: %d %v", refused.callID, status, result)
		}
		if outcome := grantOutcome(t, planner, refused.callID); outcome != "failed" {
			t.Fatalf("%s's receipt %q", refused.callID, outcome)
		}
	}
	if len(pages.calls) != calls {
		t.Fatalf("a refused call reached the browser: %+v", pages.calls[calls:])
	}
	// The planner opens a web page in its session's own browser.
	if status, _ := g.post(t, "/v1/page/invoke", g.token, toolCallBody(planner, "call-web", agenttools.PageOpen, map[string]any{"url": "https://example.com/"})); status != http.StatusOK {
		t.Fatalf("the planner's page_open answered %d", status)
	}
	if last := pages.calls[len(pages.calls)-1]; last.Scope != agentbrowser.PlanningScope("session") || last.Owner != turn {
		t.Fatalf("the planner's web page opened in %+v", last)
	}

	agent := newBoundRun(t)
	agentGateway := newTestGateway(t, agent)
	agentGateway.servePages(pages, runs)
	if status, result := agentGateway.post(t, "/v1/run/invoke", agentGateway.token, toolCallBody(agent, "call-agent-list", agenttools.RunList, map[string]any{})); status != http.StatusConflict || result["error"] != "only the planner looks at other runs" {
		t.Fatalf("an agent's run_list: %d %v", status, result)
	}
	if runs.listed != 1 {
		t.Fatalf("listed %d times", runs.listed)
	}
}

// A closed gateway stops listening at once, even if its server hadn't taken up
// the listener yet.
func TestGatewayStopsListeningWhenClosed(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	g, err := newGateway(bound.authority, newCommandBridge(bound.authority, nil, nil, commandSandboxConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.close(context.Background()); err != nil {
		t.Fatal(err)
	}
	testutil.RequireNotListening(t, g.listener)
}
