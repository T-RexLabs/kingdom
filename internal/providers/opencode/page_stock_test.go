package opencode

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/jpeg"
	"io"
	"slices"
	"strings"
	"testing"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
)

// A builder's page call goes through Kingdom on the pinned OpenCode: the
// model is offered the page tools, its call runs in the attempt's browser,
// the model is shown the page, and the call is receipted and matched at
// settlement.
func TestStockPageCallRunsInTheAttemptsBrowser(t *testing.T) {
	h := newStockHarness(t)
	pages := &fakePages{}
	h.service.ServePages(pages)
	h.runOwner("attempt-page", "inv-page")
	req := h.builderRequest("inv-page", "attempt-page", fakeToolScript(fakeToolCall{Name: agenttools.PageOpen, Input: map[string]any{"path": "/"}}))
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-page", "inv-page")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := providerexecution.ValidateServerResponseSuccess(response.StreamObservation); err != nil {
		t.Fatal(err)
	}
	calls := h.model.Calls()
	if offered := strings.Join(calls[0].Tools, ","); offered != "edit,glob,grep,page_click,page_console,page_open,page_press,page_resize,page_snapshot,page_type,read,shell,showcase_publish,write" {
		t.Fatalf("a builder was offered %s", offered)
	}
	if results := calls[len(calls)-1].ToolResults; len(results) != 1 || results[0] != "Page: the run's app at /." {
		t.Fatalf("the model was shown %q", results)
	}
	if len(pages.calls) != 1 || pages.calls[0].Owner != (agentbrowser.Owner{Kind: agentbrowser.OwnerAttempt, ID: "attempt-page"}) || pages.calls[0].Tool != agenttools.PageOpen || string(pages.calls[0].Input) != `{"path":"/"}` {
		t.Fatalf("browser calls %+v", pages.calls)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 1 || tools[0].Name != agenttools.PageOpen || tools[0].Status != "completed" {
		t.Fatalf("projected tools %#v", tools)
	}
	var outcome string
	if err := h.db.QueryRow(`SELECT outcome FROM provider_tool_grants WHERE tool=?`, agenttools.PageOpen).Scan(&outcome); err != nil || outcome != "completed" {
		t.Fatalf("receipt %q, %v", outcome, err)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, "binding-inv-page"); err != nil {
		t.Fatal(err)
	}
}

// A screenshot reaches a model that accepts images as an image beside its
// text, through Kingdom, and a model that takes text only is never offered
// one. The stored evidence holds the image as many times as OpenCode's
// events and messages carry it.
func TestStockScreenshotIsShownToAModelThatSeesImages(t *testing.T) {
	h := newStockHarness(t)
	var encodedImage bytes.Buffer
	if err := jpeg.Encode(&encodedImage, image.NewRGBA(image.Rect(0, 0, 64, 40)), nil); err != nil {
		t.Fatal(err)
	}
	jpegBytes := encodedImage.Bytes()
	pages := &fakePages{result: agentbrowser.Result{Text: "Screenshot of the run's app at /.", Image: jpegBytes}}
	h.service.ServePages(pages)
	h.runOwner("attempt-shot", "inv-shot")
	req := h.builderRequest("inv-shot", "attempt-shot", fakeToolScript(fakeToolCall{Name: agenttools.PageScreenshot, Input: map[string]any{}}))
	req.Model = "fixture/seeing"
	var activity []ExecuteActivityObservation
	req.OnActivity = func(observation ExecuteActivityObservation) { activity = append(activity, observation) }
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-shot", "inv-shot")
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := providerexecution.ValidateServerResponseSuccess(response.StreamObservation); err != nil {
		t.Fatal(err)
	}
	calls := h.model.Calls()
	if !slices.Contains(calls[0].Tools, agenttools.PageScreenshot) {
		t.Fatalf("a model that sees images was not offered screenshots: %v", calls[0].Tools)
	}
	last := calls[len(calls)-1]
	encoded := base64.StdEncoding.EncodeToString(jpegBytes)
	if len(last.Images) != 1 || last.Images[0] != "data:image/jpeg;base64,"+encoded || !strings.Contains(strings.Join(last.ToolResults, "\n"), "Screenshot of the run's app at /.") {
		t.Fatalf("the model was shown images %q and results %q", last.Images, last.ToolResults)
	}
	copies := 0
	for _, content := range response.StreamObservation.StagedDiagnosticContent {
		reader, err := content.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		copies += strings.Count(string(raw), encoded)
	}
	// OpenCode keeps the image in its events and in its messages; more copies
	// would mean a release that stores screenshots again.
	if copies != 2 {
		t.Fatalf("the image is stored %d times in the request's evidence, want 2", copies)
	}
	// Agent Activity shows the call's text; the image is never its output.
	shown := false
	for _, observation := range activity {
		if observation.Kind != "tool" || observation.ToolName != agenttools.PageScreenshot {
			continue
		}
		if preview := observation.Output.PreviewText(); strings.Contains(preview, encoded) || strings.Contains(preview, "data:image") {
			t.Fatalf("activity shows the image as text: %q", preview)
		} else if strings.Contains(preview, "Screenshot of the run's app at /.") {
			shown = true
		}
	}
	if !shown {
		t.Fatal("activity does not show the screenshot's text")
	}

	// A text-only model is never offered the tool.
	h.runOwner("attempt-text", "inv-text")
	text := h.builderRequest("inv-text", "attempt-text", "TEXT:done")
	prepared, err = h.service.Prepare(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-text", "inv-text")
	if _, err := h.service.Execute(context.Background(), text); err != nil {
		t.Fatal(err)
	}
	if offered := h.model.Calls()[len(h.model.Calls())-1].Tools; slices.Contains(offered, agenttools.PageScreenshot) {
		t.Fatalf("a text-only model was offered screenshots: %v", offered)
	}
}
