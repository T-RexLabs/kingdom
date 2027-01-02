package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/browserinstall"
	"kingdom/internal/netaccess"
	"kingdom/internal/preview"
	"kingdom/internal/processguardian"
	"kingdom/internal/showcase"
)

type preparingBrowsers struct{}

func (preparingBrowsers) Executable(ctx context.Context) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func (preparingBrowsers) State() (agentbrowser.InstallState, error) {
	return agentbrowser.InstallFailed, fmt.Errorf("the browser could not be installed: %w", &browserinstall.MissingLibrariesError{Libraries: []string{"libnss3.so"}, Command: "sudo apt-get install libnss3"})
}

type noPreviews struct{}

func (noPreviews) Serve(context.Context, string) (preview.Status, error) {
	return preview.Status{}, nil
}
func (noPreviews) Origin(string) string { return "" }

type noShowcases struct{}

func (noShowcases) ForRun(context.Context, string) ([]showcase.Showcase, error) { return nil, nil }

type noOwners struct{}

func (noOwners) Active(context.Context, agentbrowser.Owner) (bool, error) { return true, nil }

// The run's browser shows its install, with what to do when it failed, and
// the agents' open pages; watching an agent with no page open is refused.
func TestRunBrowserShowsItsInstallAndPages(t *testing.T) {
	unavailable, _ := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, unavailable)
	if res := performJSONRequest(t, unavailable, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/browser"}); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("without browsers = %d %s", res.Code, res.Body.String())
	}

	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	db := openAPIServerTestDB(t)
	browsers, err := agentbrowser.NewManager(agentbrowser.Config{
		DB: db, Runner: runner, GuardianRuntimeRoot: t.TempDir(), StateRoot: t.TempDir(), Browsers: preparingBrowsers{},
		Previews: noPreviews{}, Showcases: noShowcases{}, Owners: noOwners{}, IdleTimeout: time.Hour,
		ShowcaseOrigin: "http://localhost:47101", Now: time.Now, NewID: func() string { return "browser_1" },
		Network: func(context.Context, agentbrowser.Scope) (netaccess.Policy, error) {
			return netaccess.Policy{Level: netaccess.Off}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{DB: db, Browsers: browsers})
	runID = seedRunViaAPI(t, handler)
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/browser"})
	if res.Code != http.StatusOK || res.Body.String() != `{"fix":"sudo apt-get install libnss3","install":"failed","pages":[],"problem":"the browser could not be installed: the browser needs system libraries that are missing: libnss3.so. Install them with: sudo apt-get install libnss3"}`+"\n" {
		t.Fatalf("browser = %d %s", res.Code, res.Body.String())
	}
	for path, want := range map[string]int{
		"/api/v1/runs/" + runID + "/browser/pages/attempt/attempt_1/view":     http.StatusNotFound,
		"/api/v1/runs/" + runID + "/browser/pages/planner/planning_op_1/view": http.StatusNotFound,
		"/api/v1/runs/" + runID + "/browser/pages/someone/attempt_1/view":     http.StatusBadRequest,
		"/api/v1/runs/run_missing/browser":                                    http.StatusNotFound,
	} {
		if res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: path}); res.Code != want {
			t.Fatalf("%s = %d %s", path, res.Code, res.Body.String())
		}
	}
}

// A planner turn's page is named by the planner and its chat, and counts as
// at work only while the turn is queued or running: a turn that ended has
// left its page, which closes at the next sweep.
func TestAPlannerPageIsAtWorkOnlyWhileItsTurnIs(t *testing.T) {
	_, db := newAPIServerForTest(t)
	execShowcaseSeed(t, db,
		`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session-a','Plan','custom','active','processing','/project','{}','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session-b','Plan','custom','active','ready','/project','{}','`+showcaseTestStamp+`','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,created_at) VALUES('turn-running','acp-running','session-a','reply','running','{}','`+showcaseTestStamp+`')`,
		`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,created_at) VALUES('turn-done','acp-done','session-b','reply','succeeded','{}','`+showcaseTestStamp+`')`,
	)
	s := &Server{db: db}
	for id, want := range map[string]pageOwner{
		"turn-running": {role: planningAssistantRole, planningSession: "session-a", atWork: true},
		"turn-done":    {role: planningAssistantRole, planningSession: "session-b", atWork: false},
	} {
		owner, err := s.findPageOwner(t.Context(), agentbrowser.Owner{Kind: agentbrowser.OwnerPlanner, ID: id})
		want.Owner = agentbrowser.Owner{Kind: agentbrowser.OwnerPlanner, ID: id}
		if err != nil || owner != want {
			t.Fatalf("%s: %+v, %v; want %+v", id, owner, err, want)
		}
	}
	if _, err := s.findPageOwner(t.Context(), agentbrowser.Owner{Kind: agentbrowser.OwnerPlanner, ID: "turn-missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a missing turn: %v", err)
	}
}
