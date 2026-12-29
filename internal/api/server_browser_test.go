package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"kingdom/internal/agentbrowser"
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
	return agentbrowser.InstallFailed, errors.New("the browser needs system libraries that are missing: libnss3.so. Install them with: sudo apt-get install libnss3")
}

type noPreviews struct{}

func (noPreviews) Serve(context.Context, string) (preview.Status, error) {
	return preview.Status{}, nil
}
func (noPreviews) Origin(string) string { return "" }

type noShowcases struct{}

func (noShowcases) ForRun(context.Context, string) ([]showcase.Showcase, error) { return nil, nil }

type noRuns struct{}

func (noRuns) Ended(context.Context, string) (bool, error)         { return false, nil }
func (noRuns) AttemptActive(context.Context, string) (bool, error) { return true, nil }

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
		Previews: noPreviews{}, Showcases: noShowcases{}, Runs: noRuns{}, IdleTimeout: time.Hour,
		ShowcaseOrigin: "http://localhost:47101", Now: time.Now, NewID: func() string { return "browser_1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{DB: db, Browsers: browsers})
	runID = seedRunViaAPI(t, handler)
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID + "/browser"})
	if res.Code != http.StatusOK || res.Body.String() != `{"install":"failed","pages":[],"problem":"the browser needs system libraries that are missing: libnss3.so. Install them with: sudo apt-get install libnss3"}`+"\n" {
		t.Fatalf("browser = %d %s", res.Code, res.Body.String())
	}
	for path, want := range map[string]int{
		"/api/v1/runs/" + runID + "/browser/pages/attempt_1/view": http.StatusNotFound,
		"/api/v1/runs/run_missing/browser":                        http.StatusNotFound,
	} {
		if res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: path}); res.Code != want {
			t.Fatalf("%s = %d %s", path, res.Code, res.Body.String())
		}
	}
}
