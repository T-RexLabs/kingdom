package opencode

import (
	"context"
	"net/http"
	"testing"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/core/agenttools"
	"kingdom/internal/netaccess"
	"kingdom/internal/state"
)

// The planner's page calls keep the hosts their page asked for, in its own
// browser and on a run's page it opens, and its session lists them.
func TestGatewayKeepsThePlannersPageHosts(t *testing.T) {
	t.Parallel()
	planner := newBoundPlanner(t)
	g := newTestGateway(t, planner)
	pages := &fakePages{}
	g.servePages(pages, &fakeRuns{})

	pages.result = agentbrowser.Result{Text: "Page: sqlite.org", Network: []netaccess.Visit{{Host: "sqlite.org", Port: 443, Outcome: netaccess.Reached, Requests: 2}}}
	if status, result := g.post(t, "/v1/page/invoke", g.token, toolCallBody(planner, "call-web", agenttools.PageOpen, map[string]any{"url": "https://sqlite.org/"})); status != http.StatusOK {
		t.Fatalf("page_open %d %v", status, result)
	}
	pages.result = agentbrowser.Result{Text: "Page: the run's app at /.", Network: []netaccess.Visit{{Host: "fonts.example", Port: 443, Outcome: netaccess.Refused, Reason: "Internet Access is Off", Requests: 1}}}
	if status, result := g.post(t, "/v1/run/invoke", g.token, toolCallBody(planner, "call-run", agenttools.RunOpen, map[string]any{"run": "run"})); status != http.StatusOK {
		t.Fatalf("run_open %d %v", status, result)
	}
	hosts, err := state.PlanningNetworkHosts(context.Background(), planner.db, "session")
	if err != nil {
		t.Fatal(err)
	}
	byCall := map[string]string{}
	for _, host := range hosts {
		byCall[host.CallID] = host.Host + " " + host.Outcome
	}
	if len(hosts) != 2 || byCall["call-web"] != "sqlite.org reached" || byCall["call-run"] != "fonts.example refused" {
		t.Fatalf("the session's hosts %+v", hosts)
	}
}
