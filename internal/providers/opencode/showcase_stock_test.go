package opencode

import (
	"context"
	"strings"
	"testing"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
)

// An agent's showcase is published through Kingdom: the model is told which
// version it made, the call is admitted and receipted in Kingdom, and the
// request settles like any other.
func TestStockShowcaseIsPublishedAndMatched(t *testing.T) {
	t.Parallel()
	script := fakeToolScript(fakeToolCall{Name: "showcase_publish", Input: map[string]any{"title": "Mockup", "html": "<!doctype html><p>Hello</p>"}})
	for _, owner := range []string{"planning", "run"} {
		t.Run(owner, func(t *testing.T) {
			h := newStockHarness(t)
			var activity []ExecuteActivityObservation
			var response ExecuteResponse
			var binding string
			if owner == "planning" {
				req := h.planningRequest("inv-show", "op-show", script)
				req.OnActivity = func(observation ExecuteActivityObservation) { activity = append(activity, observation) }
				var err error
				if _, response, err = h.run("session-show", "op-show", "inv-show", req); err != nil {
					t.Fatal(err)
				}
				binding = "binding-inv-show"
			} else {
				h.runOwner("attempt-show", "inv-show")
				req := h.builderRequest("inv-show", "attempt-show", script)
				req.OnActivity = func(observation ExecuteActivityObservation) { activity = append(activity, observation) }
				prepared, err := h.service.Prepare(context.Background(), req)
				if err != nil {
					t.Fatal(err)
				}
				h.bindRun(prepared, "attempt-show", "inv-show")
				if response, err = h.service.Execute(context.Background(), req); err != nil {
					t.Fatal(err)
				}
				binding = "binding-inv-show"
			}
			if err := providerexecution.ValidateServerResponseSuccess(response.StreamObservation); err != nil {
				t.Fatal(err)
			}
			calls := h.model.Calls()
			const told = `Published "Mockup" as version 1.`
			if results := calls[len(calls)-1].ToolResults; len(results) != 1 || results[0] != told {
				t.Fatalf("the model was told %q", results)
			}
			tools := response.StreamObservation.Request.Terminal.Tools
			if len(tools) != 1 || tools[0].Name != "showcase_publish" || tools[0].Status != "completed" {
				t.Fatalf("projected tools %#v", tools)
			}
			var outcome string
			var html string
			if err := h.db.QueryRow(`SELECT g.outcome,v.html FROM provider_tool_grants g JOIN showcase_versions v ON v.grant_id=g.grant_id`).Scan(&outcome, &html); err != nil || outcome != "completed" || html != "<!doctype html><p>Hello</p>" {
				t.Fatalf("stored outcome %q html %q: %v", outcome, html, err)
			}
			if err := providerrequest.RequireResourcesClosedTx(context.Background(), h.db, binding); err != nil {
				t.Fatal(err)
			}
			shown := false
			for _, observation := range activity {
				if observation.Kind == "tool" && observation.ToolName == "showcase_publish" && strings.Contains(observation.Output.PreviewText(), told) {
					shown = true
				}
			}
			if !shown {
				t.Fatalf("activity does not show the publish with its result: %+v", activity)
			}
		})
	}
}
