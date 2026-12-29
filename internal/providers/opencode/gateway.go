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
	// Paths are the files and directories the input names.
	Paths []string `json:"paths"`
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
	// pages run page calls once Kingdom's runtime, which owns the browsers,
	// is up; until then a page call fails.
	pages PageTools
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
	g.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = g.server.Serve(listener) }()
	return g, nil
}

func (g *gateway) url() string { return "http://" + g.listener.Addr().String() }

func (g *gateway) close(ctx context.Context) error {
	return g.server.Shutdown(ctx)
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
	grant, err := g.commands.admitFileTool(ctx, providerrequest.ToolCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: in.Tool, Input: in.Input}, in.Paths)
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

func (g *gateway) servePages(pages PageTools) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pages = pages
}

// invokePage runs one page call in the browser of its run, in the tab of its
// attempt. Its grant is durable before the browser acts, and its receipt
// records how the call ended, even when the call's request ends meanwhile.
func (g *gateway) invokePage(ctx context.Context, raw json.RawMessage) (any, error) {
	var in pageInvocation
	if err := decodeStrict(raw, &in); err != nil {
		return nil, err
	}
	if !agenttools.IsPage(in.Tool) {
		return nil, fmt.Errorf("%q is not a page tool", in.Tool)
	}
	g.mu.Lock()
	pages := g.pages
	g.mu.Unlock()
	if pages == nil {
		return nil, errors.New("page tools are not available")
	}
	grant, owner, err := g.authority.AdmitKingdomTool(ctx, providerrequest.ToolCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: in.Tool, Input: in.Input})
	if err != nil {
		return nil, err
	}
	if !grant.Execute {
		if in.Tool == agenttools.PageScreenshot {
			return nil, errors.New("this screenshot was already taken; call page_screenshot again to take another")
		}
		return nil, errors.New("this page call already ran; call page_snapshot to see the page")
	}
	result, failure := agentbrowser.Result{}, errors.New("page tools work only in a run")
	if owner.Kind == providerrequest.OwnerRun {
		result, failure = pages.Act(ctx, agentbrowser.Call{Owner: agentbrowser.Owner{Kind: agentbrowser.OwnerAttempt, ID: owner.AttemptID}, RunID: owner.RunID, Tool: in.Tool, Input: in.Input})
	}
	outcome, started := "completed", true
	if failure != nil {
		outcome = "failed"
	}
	receipt := providerrequest.ToolReceipt{GrantID: grant.ID, Digest: grant.Digest, Outcome: outcome, Started: &started}
	// A screenshot is kept with the receipt, so it exists exactly when its
	// call completed.
	var keep func(context.Context, *sql.Tx, time.Time) error
	var keepErr error
	if capture := result.Capture; failure == nil && capture != nil {
		keep = func(ctx context.Context, tx *sql.Tx, now time.Time) error {
			_, keepErr = captures.Record(ctx, tx, captures.Shot{
				GrantID: grant.ID, RunID: owner.RunID, AttemptID: owner.AttemptID, MessageID: in.MessageID, CallID: in.CallID,
				Address: capture.Address, Title: capture.Title, Width: capture.Width, Height: capture.Height, PNG: capture.PNG,
			}, now)
			return keepErr
		}
	}
	finishCtx := context.WithoutCancel(ctx)
	if err := g.authority.FinishTool(finishCtx, in.Identity, receipt, keep); err != nil {
		if keepErr == nil {
			return nil, errors.Join(failure, err)
		}
		// The screenshot could not be kept, so the call failed.
		receipt.Outcome = "failed"
		return nil, errors.Join(fmt.Errorf("keep the screenshot: %w", keepErr), g.authority.FinishTool(finishCtx, in.Identity, receipt, nil))
	}
	if failure != nil {
		return nil, failure
	}
	response := map[string]string{"text": result.Text}
	if len(result.Image) > 0 {
		response["image"] = base64.StdEncoding.EncodeToString(result.Image)
	}
	return response, nil
}
