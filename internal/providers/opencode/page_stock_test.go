package opencode

import (
	"context"
	"strings"
	"testing"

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
	if len(pages.calls) != 1 || pages.calls[0].AttemptID != "attempt-page" || pages.calls[0].Tool != agenttools.PageOpen || string(pages.calls[0].Input) != `{"path":"/"}` {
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
