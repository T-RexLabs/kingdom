package opencode

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/captures"
	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/loopback"
	"kingdom/internal/showcase"
)

const gatewayBodyLimit = 8 << 20

// gatewayHeartbeat is how often a call still in progress sends a newline. The
// plugin's fetch fails a response that stays silent for about five minutes, and
// a shell command or a file tool waiting behind one can take much longer.
// Whitespace before a JSON value is valid JSON, so the plugin parses the body
// unchanged.
const gatewayHeartbeat = 30 * time.Second

// toolAdmission is the plugin's request to run one of OpenCode's own tools.
type toolAdmission struct {
	Identity  providerexecution.RequestIdentity `json:"identity"`
	MessageID string                            `json:"messageID"`
	CallID    string                            `json:"callID"`
	Tool      string                            `json:"tool"`
	Input     json.RawMessage                   `json:"input"`
	// Paths are the files and directories the input names, reported for a
	// tool that names them and absent for one that names none.
	Paths []string `json:"paths,omitempty"`
}

// toolReceipt reports how an admitted tool ended. It is also the
// durable outbox record, so recovery can deliver it after a failed attempt.
type toolReceipt struct {
	Identity       providerexecution.RequestIdentity `json:"identity"`
	GrantID        string                            `json:"grantID"`
	IdentityDigest string                            `json:"identityDigest"`
	Outcome        string                            `json:"outcome"`
	Started        *bool                             `json:"started"`
}

func (r toolReceipt) providerReceipt() providerrequest.ToolReceipt {
	return providerrequest.ToolReceipt{GrantID: r.GrantID, Digest: r.IdentityDigest, Outcome: r.Outcome, Started: r.Started}
}

// showcasePublication is the plugin's request to publish one showcase_publish
// call's page.
type showcasePublication struct {
	Identity  providerexecution.RequestIdentity `json:"identity"`
	MessageID string                            `json:"messageID"`
	CallID    string                            `json:"callID"`
	Input     json.RawMessage                   `json:"input"`
}

// pageInvocation is the plugin's request to run one page tool call.
type pageInvocation struct {
	Identity  providerexecution.RequestIdentity `json:"identity"`
	MessageID string                            `json:"messageID"`
	CallID    string                            `json:"callID"`
	Tool      string                            `json:"tool"`
	Input     json.RawMessage                   `json:"input"`
}

// PageTools run page tool calls in the browser of the call's run.
type PageTools interface {
	Act(ctx context.Context, call agentbrowser.Call) (agentbrowser.Result, error)
}

// RunLooks give the planner its look at the project's runs.
type RunLooks interface {
	List(ctx context.Context) (string, error)
	Screenshot(ctx context.Context, captureID string) (string, []byte, error)
	Exists(ctx context.Context, runID string) error
	// RecordView notes in tx that the planning session opened the run.
	RecordView(ctx context.Context, tx *sql.Tx, sessionID, runID string, now time.Time) error
}

type commandCancellation struct {
	Identity providerexecution.RequestIdentity `json:"identity"`
}

// gateway is the loopback ingress through which the Kingdom plugin asks for
// admissions and reports receipts. The bearer token authenticates the plugin;
// the identity inside each call selects the durable binding that decides it.
type gateway struct {
	authority *providerrequest.Authority
	commands  *commandBridge
	token     string
	listener  net.Listener
	server    *http.Server
	heartbeat time.Duration

	mu sync.Mutex
	// pages run page calls, and runs the planner's run tools, once Kingdom's
	// runtime, which owns the browsers, is up; until then such a call fails.
	pages PageTools
	runs  RunLooks
}

func newGateway(authority *providerrequest.Authority, commands *commandBridge) (*gateway, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, fmt.Errorf("generate gateway credential: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the OpenCode plugin: %w", err)
	}
	g := &gateway{authority: authority, commands: commands, token: hex.EncodeToString(secret[:]), listener: listener, heartbeat: gatewayHeartbeat}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/tool/admit", g.handle(g.admit))
	mux.HandleFunc("/v1/tool/finish", g.handle(g.finish))
	mux.HandleFunc("/v1/command/invoke", g.handle(g.invoke))
	mux.HandleFunc("/v1/command/cancel", g.handle(g.cancel))
	mux.HandleFunc("/v1/showcase/publish", g.handle(g.publishShowcase))
	mux.HandleFunc("/v1/page/invoke", g.handle(g.invokePage))
	mux.HandleFunc("/v1/run/invoke", g.handle(g.invokeRun))
	g.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = g.server.Serve(listener) }()
	return g, nil
}

func (g *gateway) url() string { return "http://" + g.listener.Addr().String() }

func (g *gateway) close(ctx context.Context) error {
	return errors.Join(g.server.Shutdown(ctx), loopback.Close(g.listener))
}

func (g *gateway) authorized(r *http.Request) bool {
	presented := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(presented), []byte(g.token)) == 1
}

// handle decodes one strict JSON request and reports every refusal as an
// error, which the plugin turns into a failed tool call. While the route runs,
// the response sends a heartbeat; once it has, the status is committed as OK and
// a refusal is reported in the body alone.
func (g *gateway) handle(route func(context.Context, json.RawMessage) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || !g.authorized(r) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "forbidden"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, gatewayBodyLimit))
		if err != nil {
			respond(w, false, nil, err)
			return
		}
		type outcome struct {
			response any
			err      error
		}
		done := make(chan outcome, 1)
		go func() {
			response, err := route(r.Context(), raw)
			done <- outcome{response, err}
		}()
		heartbeat := time.NewTicker(g.heartbeat)
		defer heartbeat.Stop()
		committed := false
		for {
			select {
			case result := <-done:
				respond(w, committed, result.response, result.err)
				return
			case <-heartbeat.C:
				committed = true
				_, _ = w.Write([]byte("\n"))
				_ = http.NewResponseController(w).Flush()
			}
		}
	}
}

func respond(w http.ResponseWriter, committed bool, response any, err error) {
	if err != nil {
		if !committed {
			w.WriteHeader(http.StatusConflict)
		}
		response = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(response)
}

func decodeStrict(raw json.RawMessage, destination any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

func (g *gateway) admit(ctx context.Context, raw json.RawMessage) (any, error) {
	var in toolAdmission
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	call := providerrequest.ToolCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: in.Tool, Input: in.Input}
	var grant providerrequest.Grant
	var err error
	switch tool, _ := agenttools.Lookup(in.Tool); {
	case tool.Runner != agenttools.OpenCode:
		err = fmt.Errorf("%s is not a tool OpenCode runs", in.Tool)
	case tool.Paths:
		grant, err = g.commands.admitFileTool(ctx, call, in.Paths)
	case in.Paths != nil:
		err = fmt.Errorf("%s names no paths", in.Tool)
	default:
		// A tool that uses no files neither waits for commands nor is checked
		// against the workspace; Kingdom still grants the exact call once.
		grant, err = g.authority.AdmitTool(ctx, call)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"execute": grant.Execute, "grantID": grant.ID, "identityDigest": grant.Digest}, nil
}

func (g *gateway) finish(ctx context.Context, raw json.RawMessage) (any, error) {
	var receipt toolReceipt
	if err := decodeStrict(raw, &receipt); err != nil {
		return nil, err
	}
	// The tool has ended even if its receipt cannot be recorded yet.
	g.commands.finishFileTool(receipt.Identity, receipt.GrantID)
	if err := g.authority.FinishTool(ctx, receipt.Identity, receipt.providerReceipt(), nil); err != nil {
		return nil, err
	}
	return map[string]bool{"acknowledged": true}, nil
}

func (g *gateway) invoke(ctx context.Context, raw json.RawMessage) (any, error) {
	var in commandInput
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	return g.commands.invoke(ctx, in)
}

func (g *gateway) cancel(ctx context.Context, raw json.RawMessage) (any, error) {
	var in commandCancellation
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	if err := g.commands.cancel(ctx, in.Identity); err != nil {
		return nil, err
	}
	return map[string]bool{"closed": true}, nil
}

func (g *gateway) publishShowcase(ctx context.Context, raw json.RawMessage) (any, error) {
	var in showcasePublication
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	version, err := showcase.Publish(ctx, g.authority, providerrequest.ToolCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: agenttools.ShowcasePublish, Input: in.Input})
	if err != nil {
		return nil, err
	}
	return map[string]string{"text": fmt.Sprintf("Published %q as version %d.", version.Title, version.Number)}, nil
}

func (g *gateway) servePages(pages PageTools, runs RunLooks) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pages, g.runs = pages, runs
}

// browsers returns the page tools and the planner's look at runs, once
// Kingdom's runtime serves them.
func (g *gateway) browsers() (PageTools, RunLooks, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pages == nil || g.runs == nil {
		return nil, nil, errors.New("page tools are not available")
	}
	return g.pages, g.runs, nil
}

// keep writes what an admitted call made in the transaction of its receipt.
type keep func(context.Context, *sql.Tx, time.Time) error

// invokePage runs one page call in the browser of its run, in the page of
// its attempt or planner turn. Its grant is durable before the browser acts,
// and its receipt records how the call ended, even when the call's request
// ends meanwhile.
func (g *gateway) invokePage(ctx context.Context, raw json.RawMessage) (any, error) {
	var in pageInvocation
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	if !agenttools.IsPage(in.Tool) {
		return nil, fmt.Errorf("%q is not a page tool", in.Tool)
	}
	pages, _, err := g.browsers()
	if err != nil {
		return nil, err
	}
	grant, owner, err := g.admitOnce(ctx, in)
	if err != nil {
		return nil, err
	}
	result, failure := pages.Act(ctx, browserCall(owner, in.Tool, in.Input))
	// A screenshot and the hosts the page asked for are kept with the
	// receipt, so they exist exactly when their call completed.
	keepWithReceipt := func(ctx context.Context, tx *sql.Tx, now time.Time) error {
		// A page of the planner's own browser shows no run, so its screenshot
		// is shown to the model and not kept as a run's evidence.
		if capture := result.Capture; failure == nil && capture != nil && capture.RunID != "" {
			if _, err := captures.Record(ctx, tx, captures.Shot{
				GrantID: grant.ID, RunID: capture.RunID, Taker: taker(owner), MessageID: in.MessageID, CallID: in.CallID,
				Address: capture.Address, Title: capture.Title, Width: capture.Width, Height: capture.Height, PNG: capture.PNG,
			}, now); err != nil {
				return fmt.Errorf("keep the screenshot: %w", err)
			}
		}
		return providerrequest.RecordToolNetworkTx(ctx, tx, grant.ID, result.Network)
	}
	if err := g.settle(ctx, in.Identity, grant, failure, keepWithReceipt); err != nil {
		return nil, err
	}
	return toolResult(result.Text, result.Image), nil
}

// invokeRun runs one of the planner's run tools: listing the project's runs,
// opening one's page, or viewing a run's screenshot.
func (g *gateway) invokeRun(ctx context.Context, raw json.RawMessage) (any, error) {
	var in pageInvocation
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	if !agenttools.IsRun(in.Tool) {
		return nil, fmt.Errorf("%q is not a run tool", in.Tool)
	}
	pages, runs, err := g.browsers()
	if err != nil {
		return nil, err
	}
	grant, owner, err := g.admitOnce(ctx, in)
	if err != nil {
		return nil, err
	}
	var text string
	var image []byte
	var keepView keep
	failure := error(nil)
	switch {
	case owner.Kind != providerrequest.OwnerPlanning:
		failure = errors.New("only the planner looks at other runs")
	case in.Tool == agenttools.RunList:
		text, failure = runs.List(ctx)
	case in.Tool == agenttools.ScreenshotView:
		var input struct {
			Screenshot string `json:"screenshot"`
		}
		if failure = decodeStrict(in.Input, &input); failure == nil {
			text, image, failure = runs.Screenshot(ctx, strings.TrimSpace(input.Screenshot))
		}
	case in.Tool == agenttools.RunOpen:
		var runID string
		var open json.RawMessage
		if runID, open, failure = splitRun(in.Input); failure == nil {
			failure = runs.Exists(ctx, runID)
		}
		if failure == nil {
			call := browserCall(owner, agenttools.PageOpen, open)
			call.Scope = agentbrowser.RunScope(runID)
			var result agentbrowser.Result
			result, failure = pages.Act(ctx, call)
			text = result.Text
			// The planning session keeps the runs it looked at, so it can
			// show their Live Apps, and the hosts the page asked for.
			opened := failure == nil
			keepView = func(ctx context.Context, tx *sql.Tx, now time.Time) error {
				if opened {
					if err := runs.RecordView(ctx, tx, owner.PlanningSessionID, runID, now); err != nil {
						return err
					}
				}
				return providerrequest.RecordToolNetworkTx(ctx, tx, grant.ID, result.Network)
			}
		}
	}
	if err := g.settle(ctx, in.Identity, grant, failure, keepView); err != nil {
		return nil, err
	}
	return toolResult(text, image), nil
}

// admitOnce admits a call Kingdom runs outside the database. A call admitted
// before is not run again: its effect, such as a click, already happened.
func (g *gateway) admitOnce(ctx context.Context, in pageInvocation) (providerrequest.Grant, providerrequest.OwnerRecord, error) {
	grant, owner, err := g.authority.AdmitKingdomTool(ctx, providerrequest.ToolCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: in.Tool, Input: in.Input})
	if err != nil {
		return grant, owner, err
	}
	if !grant.Execute {
		switch in.Tool {
		case agenttools.PageScreenshot:
			err = errors.New("this screenshot was already taken; call page_screenshot again to take another")
		case agenttools.RunList, agenttools.ScreenshotView:
			err = fmt.Errorf("this call already ran; call %s again", in.Tool)
		default:
			err = errors.New("this page call already ran; call page_snapshot to see the page")
		}
	}
	return grant, owner, err
}

// settle records how an admitted call ended, with what it made, and returns
// the call's failure. made is kept whether the call failed or not, since a
// failed page call still asked for hosts; what cannot be kept fails the call.
func (g *gateway) settle(ctx context.Context, identity providerexecution.RequestIdentity, grant providerrequest.Grant, failure error, made keep) error {
	outcome, started := "completed", true
	if failure != nil {
		outcome = "failed"
	}
	receipt := providerrequest.ToolReceipt{GrantID: grant.ID, Digest: grant.Digest, Outcome: outcome, Started: &started}
	var keepErr error
	var record func(context.Context, *sql.Tx, time.Time) error
	if made != nil {
		record = func(ctx context.Context, tx *sql.Tx, now time.Time) error {
			keepErr = made(ctx, tx, now)
			return keepErr
		}
	}
	finishCtx := context.WithoutCancel(ctx)
	if err := g.authority.FinishTool(finishCtx, identity, receipt, record); err != nil {
		if keepErr == nil {
			return errors.Join(failure, err)
		}
		receipt.Outcome = "failed"
		return errors.Join(keepErr, g.authority.FinishTool(finishCtx, identity, receipt, nil))
	}
	return failure
}

// browserCall is a page call in its owner's browser. An attempt's pages are
// in its run's; a planner opens web pages in its session's own browser, and
// a run's page with run_open; its other calls act on the page it has open.
func browserCall(owner providerrequest.OwnerRecord, tool string, input json.RawMessage) agentbrowser.Call {
	if owner.Kind == providerrequest.OwnerPlanning {
		call := agentbrowser.Call{Owner: agentbrowser.Owner{Kind: agentbrowser.OwnerPlanner, ID: owner.PlanningOperationID}, Tool: tool, Input: input}
		if tool == agenttools.PageOpen {
			call.Scope = agentbrowser.PlanningScope(owner.PlanningSessionID)
		}
		return call
	}
	return agentbrowser.Call{Owner: agentbrowser.Owner{Kind: agentbrowser.OwnerAttempt, ID: owner.AttemptID}, Scope: agentbrowser.RunScope(owner.RunID), Tool: tool, Input: input}
}

// taker is who took a screenshot, by the request's owner.
func taker(owner providerrequest.OwnerRecord) captures.Taker {
	if owner.Kind == providerrequest.OwnerPlanning {
		return captures.Taker{PlanningSessionID: owner.PlanningSessionID, PlanningOperationID: owner.PlanningOperationID}
	}
	return captures.Taker{AttemptID: owner.AttemptID}
}

// splitRun takes run_open's run out of its input; the rest is page_open's.
func splitRun(input json.RawMessage) (string, json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &fields); err != nil {
			return "", nil, fmt.Errorf("the input is not valid: %w", err)
		}
	}
	var runID string
	if err := json.Unmarshal(fields["run"], &runID); err != nil || strings.TrimSpace(runID) == "" {
		return "", nil, errors.New("give run: the ID of a run, from run_list")
	}
	delete(fields, "run")
	rest, err := json.Marshal(fields)
	return strings.TrimSpace(runID), rest, err
}

func toolResult(text string, image []byte) map[string]string {
	response := map[string]string{"text": text}
	if len(image) > 0 {
		response["image"] = base64.StdEncoding.EncodeToString(image)
	}
	return response
}
