package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/preview"
	"kingdom/internal/processguardian"
)

type previewTestRuns struct{ folder string }

func (r previewTestRuns) Folder(context.Context, string) (string, error) {
	if r.folder == "" {
		return "", preview.ErrNoFolder
	}
	return r.folder, nil
}
func (previewTestRuns) Ended(context.Context, string) (bool, error) { return false, nil }

type previewTestSandboxes struct{}

func (previewTestSandboxes) ServerSandbox(context.Context, string, string, string, string) (processguardian.SandboxSpec, error) {
	return processguardian.SandboxSpec{}, nil
}

func (previewTestSandboxes) SetupSandbox(context.Context, string, string, string, string, string) (processguardian.SandboxSpec, func(processguardian.Result), error) {
	return processguardian.SandboxSpec{}, nil, nil
}

func (previewTestSandboxes) HoldFolder(context.Context, string) (func(), error) {
	return func() {}, nil
}

type previewTestRunner struct{}

func (previewTestRunner) Start(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
	panic("no preview server starts in these tests")
}

func newPreviewAPITest(t *testing.T, folder string) (http.Handler, string) {
	t.Helper()
	db := openAPIServerTestDB(t)
	previews, err := preview.NewManager(preview.Config{
		DB: db, Runner: previewTestRunner{}, Sandboxes: previewTestSandboxes{}, Runs: previewTestRuns{folder: folder},
		StateRoot: t.TempDir(), LogRoot: t.TempDir(), GuardianRuntimeRoot: t.TempDir(),
		IdleTimeout: time.Hour, UIOrigin: "http://127.0.0.1:47100", Now: time.Now, NewID: func() string { return "preview_test" },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{DB: db, Previews: previews})
	return handler, seedRunViaAPI(t, handler)
}

func TestRunPreviewEndpointsAnswerForKnownRuns(t *testing.T) {
	handler, runID := newPreviewAPITest(t, t.TempDir())
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/preview"})
	var status gen.RunPreview
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil || status.State != gen.RunPreviewStateStopped || status.Output == nil || status.Declared {
		t.Fatalf("status: %d %s", res.Code, res.Body)
	}
	// A run folder without kingdom.yaml has nothing to preview, and the
	// caller is told what to fix.
	res = performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs/" + runID + "/preview/start", idempotencyKey: t.Name() + "-start"})
	if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "kingdom.yaml") {
		t.Fatalf("start without kingdom.yaml: %d %s", res.Code, res.Body)
	}
	res = performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs/" + runID + "/preview/stop", idempotencyKey: t.Name() + "-stop"})
	if res.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", res.Code, res.Body)
	}
	res = performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/run-unknown/preview"})
	if res.Code != http.StatusNotFound {
		t.Fatalf("unknown run: %d %s", res.Code, res.Body)
	}
}

// A run declares a preview once the crew writes kingdom.yaml in its folder.
func TestRunPreviewSaysWhetherTheRunDeclaresOne(t *testing.T) {
	folder := t.TempDir()
	handler, runID := newPreviewAPITest(t, folder)
	if err := os.WriteFile(filepath.Join(folder, preview.DeclarationFile), []byte("preview:\n  command: npm run dev\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/preview"})
	var status gen.RunPreview
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil || !status.Declared {
		t.Fatalf("status: %d %s", res.Code, res.Body)
	}
}

func TestRunPreviewStartRefusesARunWithoutItsFolder(t *testing.T) {
	handler, runID := newPreviewAPITest(t, "")
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs/" + runID + "/preview/start", idempotencyKey: t.Name() + "-start"})
	if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "no longer exists") {
		t.Fatalf("start without a folder: %d %s", res.Code, res.Body)
	}
}

func TestRunPreviewEndpointsNeedPreviews(t *testing.T) {
	handler, _ := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/preview"})
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("without previews: %d %s", res.Code, res.Body)
	}
}

// A viewer gets the preview's status first, then follows it.
func TestRunPreviewEventsStartWithTheStatus(t *testing.T) {
	handler, runID := newPreviewAPITest(t, t.TempDir())
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/runs/"+runID+"/preview/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+apiTestOperatorCredential)
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	lines := bufio.NewScanner(res.Body)
	var event, data string
	for (event == "" || data == "") && lines.Scan() {
		if value, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			event = value
		}
		if value, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
			data = value
		}
	}
	var status gen.RunPreview
	if event != "status" || json.Unmarshal([]byte(data), &status) != nil || status.State != gen.RunPreviewStateStopped {
		t.Fatalf("first event %q %q", event, data)
	}
}

func TestRunPreviewReinstallNeedsAKingdomYAML(t *testing.T) {
	handler, runID := newPreviewAPITest(t, t.TempDir())
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/runs/" + runID + "/preview/reinstall", idempotencyKey: t.Name()})
	if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "kingdom.yaml") {
		t.Fatalf("reinstall without kingdom.yaml: %d %s", res.Code, res.Body)
	}
}
