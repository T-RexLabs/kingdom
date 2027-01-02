//go:build darwin || linux

package agentbrowser

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kingdom/internal/browserinstall"
	"kingdom/internal/core/agenttools"
	"kingdom/internal/loopback"
	"kingdom/internal/preview"
	"kingdom/internal/processguardian"
	"kingdom/internal/showcase"
	"kingdom/internal/testutil/testdb"

	"kingdom/internal/netaccess"
)

func TestMain(m *testing.M) {
	if code, handled := processguardian.DispatchHiddenMode(os.Args); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// The real-browser tests install the pinned browser into this folder. make
// test-sandbox sets it; without it they skip.
const cacheEnv = "KINGDOM_TEST_BROWSER_CACHE"

// serveLoopback serves handler on both loopback addresses, as Kingdom's own
// listeners do, and returns its localhost origin.
func serveLoopback(t *testing.T, handler http.Handler) string {
	t.Helper()
	listeners, port, err := loopback.Listen()
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	for _, listener := range listeners {
		go func() { _ = server.Serve(listener) }()
	}
	t.Cleanup(func() { _ = server.Close() })
	return "http://localhost:" + strconv.Itoa(port)
}

func page(title, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!doctype html><title>%s</title>%s", title, body)
	})
}

// testApp is a run's app as its preview front serves it.
func testApp() http.Handler {
	pages := http.NewServeMux()
	pages.Handle("/", page("Home", `<h1>Home</h1><a href="/about">About</a><button onclick="console.error('broken button')">Break</button>`))
	pages.Handle("/about", page("About", `<h1>About us</h1><a href="http://example.com/">Elsewhere</a>`))
	return pages
}

type fakePreviews struct {
	mu     sync.Mutex
	status preview.Status
	err    error
	serves atomic.Int32
}

func (p *fakePreviews) Serve(context.Context, string) (preview.Status, error) {
	p.serves.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status, p.err
}

func (p *fakePreviews) Origin(string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.TrimSuffix(p.status.URL, "/")
}

type fakeShowcases struct{ showcases []showcase.Showcase }

func (s fakeShowcases) ForRun(context.Context, string) ([]showcase.Showcase, error) {
	return s.showcases, nil
}

type fakeOwners struct {
	mu       sync.Mutex
	finished map[Owner]bool
}

func (o *fakeOwners) Active(_ context.Context, owner Owner) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.finished[owner], nil
}

func (o *fakeOwners) finish(owner Owner) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finished == nil {
		o.finished = map[Owner]bool{}
	}
	o.finished[owner] = true
}

func attempt(id string) Owner { return Owner{Kind: OwnerAttempt, ID: id} }

func plannerTurn(id string) Owner { return Owner{Kind: OwnerPlanner, ID: id} }

type browserFixture struct {
	manager  *Manager
	db       *sql.DB
	previews *fakePreviews
	owners   *fakeOwners
	state    string
	app      string
}

// count runs a query that counts rows.
func (f *browserFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const mockupHTML = `<!doctype html><title>Mockup</title><h1>Planned dashboard</h1>`

// newBrowserFixture runs a manager whose run has an app at a preview front
// and a showcase "Mockup" in two versions.
func newBrowserFixture(t *testing.T, idle time.Duration) *browserFixture {
	t.Helper()
	cache := os.Getenv(cacheEnv)
	if cache == "" {
		t.Skipf("set %s to run the pinned browser", cacheEnv)
	}
	guardians := t.TempDir()
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: guardians, CancelGrace: 2 * time.Second, CancelForce: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(t.Context()); err != nil {
		t.Fatal(err)
	}
	app := serveLoopback(t, testApp())
	contents := http.NewServeMux()
	contents.Handle("GET "+showcase.ContentPath("shc_1", "v2digest"), page("Mockup", `<h1>Planned dashboard</h1>`))
	showcases := serveLoopback(t, contents)
	db := testdb.Open(t)
	previews := &fakePreviews{status: preview.Status{State: preview.StateReady, URL: app + "/"}}
	owners := &fakeOwners{}
	installation := newInstallation(func(ctx context.Context) (string, func(), error) {
		installed, err := browserinstall.Install(ctx, cache)
		if err != nil {
			return "", nil, err
		}
		return installed.Executable, func() { _ = installed.Close() }, nil
	})
	t.Cleanup(installation.Close)
	var ids atomic.Int64
	state := t.TempDir()
	manager, err := NewManager(Config{
		Network: offNetwork,
		DB:      db, Runner: runner, GuardianRuntimeRoot: guardians, StateRoot: state,
		Browsers: installation, Previews: previews, Owners: owners, IdleTimeout: idle,
		Showcases: fakeShowcases{showcases: []showcase.Showcase{{ID: "shc_1", Title: "Mockup", Versions: []showcase.Version{
			{ShowcaseID: "shc_1", Title: "Mockup", Number: 1, SHA256: "v1digest"},
			{ShowcaseID: "shc_1", Title: "Mockup", Number: 2, SHA256: "v2digest"},
		}}}},
		ShowcaseOrigin: showcases,
		Now:            time.Now,
		NewID:          func() string { return fmt.Sprintf("browser_%d", ids.Add(1)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return &browserFixture{manager: manager, db: db, previews: previews, owners: owners, state: state, app: app}
}

// call is a page call of an attempt in run_1.
func (f *browserFixture) call(t *testing.T, attemptID, tool string, input any) (Result, error) {
	t.Helper()
	return f.callAs(t, attempt(attemptID), "run_1", tool, input)
}

// callAs is a page call of any owner; runID is empty for a planner's call on
// the page it has open.
func (f *browserFixture) callAs(t *testing.T, owner Owner, runID, tool string, input any) (Result, error) {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return f.manager.Act(t.Context(), Call{Owner: owner, Scope: scopeOf(runID), Tool: tool, Input: raw})
}

// browsers is how many runs' browsers the manager keeps.
func (f *browserFixture) browsers() int {
	f.manager.mu.Lock()
	defer f.manager.mu.Unlock()
	return len(f.manager.browsers)
}

// act is call for the result's text.
func (f *browserFixture) act(t *testing.T, attemptID, tool string, input any) (string, error) {
	t.Helper()
	result, err := f.call(t, attemptID, tool, input)
	return result.Text, err
}

func (f *browserFixture) mustAct(t *testing.T, attemptID, tool string, input any) string {
	t.Helper()
	result, err := f.act(t, attemptID, tool, input)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return result
}

func (f *browserFixture) openRecords(t *testing.T) int {
	return f.count(t, `SELECT count(*) FROM browser_instances WHERE quiescent_at IS NULL`)
}

// waitClosed waits until no browser record is open.
func (f *browserFixture) waitClosed(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for f.openRecords(t) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the browser record stayed open")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

var refOfLink = regexp.MustCompile(`link "About" \[ref=(e\d+)\]`)

func refOf(t *testing.T, result string, pattern *regexp.Regexp) string {
	t.Helper()
	match := pattern.FindStringSubmatch(result)
	if match == nil {
		t.Fatalf("no ref in:\n%s", result)
	}
	return match[1]
}

// The first page call starts the run's browser, recorded before it runs, and
// the agent sees the app's page by its path with a fresh snapshot, marked as
// untrusted.
func TestOpenStartsTheBrowserAndShowsTheApp(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	result := f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]string{"path": "/about"})
	for _, want := range []string{untrustedNote, `Page: the run's app at /about titled "About", 1280×800.`, `heading "About us"`, "No console errors"} {
		if !strings.Contains(result, want) {
			t.Fatalf("the result lacks %q:\n%s", want, result)
		}
	}
	if f.openRecords(t) != 1 || f.previews.serves.Load() != 1 {
		t.Fatalf("%d open records, %d serves", f.openRecords(t), f.previews.serves.Load())
	}
}

// A click acts on the page by a snapshot's ref, and the result is the page it
// led to; console errors come with the next result once.
func TestClickFollowsALinkAndConsoleErrorsAreReported(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	home := f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	broken := regexp.MustCompile(`button "Break" \[ref=(e\d+)\]`)
	clicked := f.mustAct(t, "attempt_1", agenttools.PageClick, map[string]string{"ref": refOf(t, home, broken)})
	if !strings.Contains(clicked, "[error] broken button") {
		t.Fatalf("the console error is missing:\n%s", clicked)
	}
	if again := f.mustAct(t, "attempt_1", agenttools.PageConsole, map[string]any{}); !strings.Contains(again, "No console errors") || strings.Contains(again, "Snapshot:") {
		t.Fatalf("console after the error was reported:\n%s", again)
	}
	about := f.mustAct(t, "attempt_1", agenttools.PageClick, map[string]string{"ref": refOf(t, clicked, refOfLink)})
	if !strings.Contains(about, "the run's app at /about") || !strings.Contains(about, `heading "About us"`) {
		t.Fatalf("the click did not lead to /about:\n%s", about)
	}
}

// Under Off the browser reaches only the run's addresses: a link elsewhere
// shows Kingdom's refusal, and the call says so and keeps the host.
func TestLinksElsewhereAreRefusedUnderOff(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	about := f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]string{"path": "/about"})
	elsewhere := regexp.MustCompile(`link "Elsewhere" \[ref=(e\d+)\]`)
	result, err := f.call(t, "attempt_1", agenttools.PageClick, map[string]string{"ref": refOf(t, about, elsewhere)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "Internet Access is Off") {
		t.Fatalf("the browser left the run's addresses:\n%s", result.Text)
	}
	if len(result.Network) != 1 || result.Network[0].Outcome != netaccess.Refused {
		t.Fatalf("the call's hosts = %+v", result.Network)
	}
}

// Each agent has a page of its own.
func TestEachAgentHasItsOwnPage(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]string{"path": "/about"})
	f.mustAct(t, "attempt_2", agenttools.PageOpen, map[string]string{"path": "/"})
	if first := f.mustAct(t, "attempt_1", agenttools.PageSnapshot, map[string]any{}); !strings.Contains(first, "at /about") {
		t.Fatalf("the first agent's page moved:\n%s", first)
	}
	if f.openRecords(t) != 1 {
		t.Fatalf("%d browsers for one run", f.openRecords(t))
	}
	if _, err := f.act(t, "attempt_3", agenttools.PageSnapshot, map[string]any{}); !errors.Is(err, errNoPage) {
		t.Fatalf("snapshot before opening a page: %v", err)
	}
}

// A showcase opens by title at its newest version.
func TestOpenShowcaseByTitle(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	result := f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]string{"showcase": "Mockup"})
	if !strings.Contains(result, `Page: the showcase "Mockup", version 2`) || !strings.Contains(result, `heading "Planned dashboard"`) {
		t.Fatalf("the showcase did not open:\n%s", result)
	}
	if _, err := f.act(t, "attempt_1", agenttools.PageOpen, map[string]string{"showcase": "Other"}); err == nil || !strings.Contains(err.Error(), `its showcases are "Mockup"`) {
		t.Fatalf("an unknown showcase: %v", err)
	}
}

// A browser no one used for the idle timeout stops with proof; the next call
// starts a new one and reopens the agent's page. A ref of the old page is
// not acted on.
func TestIdleBrowserStopsAndTheNextCallReopensThePage(t *testing.T) {
	f := newBrowserFixture(t, 300*time.Millisecond)
	home := f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	f.waitClosed(t)
	clicked := f.mustAct(t, "attempt_1", agenttools.PageClick, map[string]string{"ref": refOf(t, home, refOfLink)})
	if !strings.Contains(clicked, "reopened the page and did not act on it") || !strings.Contains(clicked, "the run's app at / ") {
		t.Fatalf("the click after a restart:\n%s", clicked)
	}
	if entries, err := os.ReadDir(f.state); err != nil || len(entries) != 1 {
		t.Fatalf("browser folders %v, %v: want only the running one's", entries, err)
	}
}

// The sweep closes the tab of an agent whose attempt ended, and stops and
// forgets the browser once no page is left in it.
func TestSweepClosesEndedAgentsAndStopsUnusedBrowsers(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	f.mustAct(t, "attempt_2", agenttools.PageOpen, map[string]any{})
	f.owners.finish(attempt("attempt_1"))
	if err := f.manager.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.openRecords(t) != 1 {
		t.Fatal("the browser stopped while an agent still used it")
	}
	if _, err := f.act(t, "attempt_1", agenttools.PageSnapshot, map[string]any{}); !errors.Is(err, errNoPage) {
		t.Fatalf("the ended agent's page stayed: %v", err)
	}
	f.owners.finish(attempt("attempt_2"))
	if err := f.manager.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.openRecords(t) != 0 || f.browsers() != 0 {
		t.Fatalf("the browser outlived its agents: %d records open, %d browsers kept", f.openRecords(t), f.browsers())
	}
}

// The planner looks at any run, finished ones included: its turn's page
// lives in the browser of the run it opened, its other calls act on that
// page, opening another run moves the page there, and the run it left keeps
// no browser for it. When the turn ends, nothing of it is left.
func TestThePlannerLooksAtRunsUntilItsTurnEnds(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	turn := plannerTurn("planning_op_1")
	if _, err := f.callAs(t, turn, "", agenttools.PageSnapshot, map[string]any{}); !errors.Is(err, errNoPage) {
		t.Fatalf("a snapshot before the planner opened a page: %v", err)
	}
	if _, err := f.callAs(t, turn, "run_1", agenttools.PageOpen, map[string]string{"path": "/about"}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.callAs(t, turn, "", agenttools.PageSnapshot, map[string]any{})
	if err != nil || !strings.Contains(snapshot.Text, "at /about") {
		t.Fatalf("the planner's page: %v\n%s", err, snapshot.Text)
	}
	if _, err := f.callAs(t, turn, "run_2", agenttools.PageOpen, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.openRecords(t) != 1 || f.browsers() != 1 {
		t.Fatalf("after moving to run_2: %d records open, %d browsers kept; want only run_2's", f.openRecords(t), f.browsers())
	}
	if status := f.manager.Status("run_2"); len(status.Pages) != 1 || status.Pages[0].Owner != turn {
		t.Fatalf("run_2's pages: %+v", status.Pages)
	}
	f.owners.finish(turn)
	if err := f.manager.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.openRecords(t) != 0 || f.browsers() != 0 {
		t.Fatalf("the planner's turn ended, yet %d records stay open and %d browsers kept", f.openRecords(t), f.browsers())
	}
	if _, err := f.callAs(t, turn, "", agenttools.PageSnapshot, map[string]any{}); !errors.Is(err, errNoPage) {
		t.Fatalf("the ended turn's page stayed: %v", err)
	}
}

// Opening pages in two runs at once still leaves a planner turn one page:
// the call that loses says so, and no stray page holds the other browser.
func TestAPlannerTurnKeepsOnePageWhenItOpensTwoRunsAtOnce(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	for i := range 5 {
		turn := plannerTurn(fmt.Sprintf("planning_op_%d", i))
		done := make(chan error, 2)
		for _, runID := range []string{"run_1", "run_2"} {
			go func() {
				_, err := f.callAs(t, turn, runID, agenttools.PageOpen, map[string]any{})
				done <- err
			}()
		}
		<-done
		<-done
		pages := 0
		for _, runID := range []string{"run_1", "run_2"} {
			for _, page := range f.manager.Status(runID).Pages {
				if page.Owner == turn {
					pages++
				}
			}
		}
		if pages != 1 {
			t.Fatalf("round %d: the turn has %d pages", i, pages)
		}
		f.owners.finish(turn)
	}
}

// An attempt's page and a planner turn's page are never the same page, even
// if their IDs were equal.
func TestAnAttemptAndAPlannerTurnNeverShareAPage(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "same_id", agenttools.PageOpen, map[string]string{"path": "/about"})
	if _, err := f.callAs(t, plannerTurn("same_id"), "run_1", agenttools.PageOpen, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if page := f.mustAct(t, "same_id", agenttools.PageSnapshot, map[string]any{}); !strings.Contains(page, "at /about") {
		t.Fatalf("the agent's page moved with the planner's:\n%s", page)
	}
}

// Recovery closes the record of a browser an earlier Kingdom left behind once
// its process is proven gone, and removes the folders no open record names.
func TestRecoveryClosesStoppedBrowsers(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	gone := exec.Command("/bin/sh", "-c", "exit 0")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	ownership := fmt.Sprintf(`{"GuardID":"guard_old","ChildPID":%d,"TreeID":%d,"ChildIdentityToken":"1:1","TreeIdentityToken":"1:1"}`, gone.Process.Pid, gone.Process.Pid)
	leftover, stray := filepath.Join(f.state, "browser_old"), filepath.Join(f.state, "browser_stray")
	for _, folder := range []string{leftover, stray} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`INSERT INTO browser_instances(instance_id,run_id,guard_id,ownership_json,state_dir,started_at) VALUES('browser_old','run_old','guard_old',?,?,'2026-12-28T12:00:00Z')`, ownership, leftover); err != nil {
		t.Fatal(err)
	}
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	unproven, err := f.manager.Recover(t.Context())
	if err != nil || unproven != 0 {
		t.Fatalf("recover: %d unproven, %v", unproven, err)
	}
	if n := f.count(t, `SELECT count(*) FROM browser_instances WHERE instance_id='browser_old' AND quiescence_basis='absence'`); n != 1 {
		t.Fatal("the old browser's record stayed open")
	}
	for _, folder := range []string{leftover, stray} {
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Fatalf("%s was kept: %v", folder, err)
		}
	}
	if f.openRecords(t) != 1 {
		t.Fatal("recovery closed the running browser's record")
	}
}

// Sweeps, recovery and page calls take the manager's and a browser's locks
// in one order, so running together they never deadlock.
func TestSweepRecoveryAndCallsDoNotDeadlock(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	done := make(chan error, 3)
	deadline := time.Now().Add(2 * time.Second)
	go func() {
		for time.Now().Before(deadline) {
			if _, err := f.manager.Recover(t.Context()); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	go func() {
		for time.Now().Before(deadline) {
			if err := f.manager.Sweep(t.Context()); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	go func() {
		for i := 0; time.Now().Before(deadline); i++ {
			if _, err := f.act(t, "attempt_1", agenttools.PageOpen, map[string]any{}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for range 3 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("sweeps, recovery and page calls deadlocked")
		}
	}
}

// A page call that comes while the browser is still being installed, and
// outlasts its own bound, says so instead of a bare timeout.
func TestCallDuringTheInstallSaysTheBrowserIsComing(t *testing.T) {
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	installing := newInstallation(func(ctx context.Context) (string, func(), error) {
		<-ctx.Done()
		return "", nil, ctx.Err()
	})
	t.Cleanup(installing.Close)
	app := serveLoopback(t, testApp())
	manager, err := NewManager(Config{
		Network: offNetwork,
		DB:      testdb.Open(t), Runner: runner, GuardianRuntimeRoot: t.TempDir(), StateRoot: t.TempDir(),
		Browsers: installing, Previews: &fakePreviews{status: preview.Status{State: preview.StateReady, URL: app + "/"}},
		Showcases: fakeShowcases{}, Owners: &fakeOwners{}, IdleTimeout: time.Hour, ShowcaseOrigin: app,
		Now: time.Now, NewID: func() string { return "browser_1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err = manager.Act(ctx, Call{Owner: attempt("attempt_1"), Scope: RunScope("run_1"), Tool: agenttools.PageOpen, Input: json.RawMessage(`{}`)})
	if err == nil || err.Error() != "the browser is still being installed; call the page tool again in a minute" {
		t.Fatalf("a call during the install: %v", err)
	}
}

// Waiting for the install holds no browser lock, so stopping Kingdom, the
// sweep and the idle stop never wait behind a call that waits for it.
func TestCloseDoesNotWaitForACallWaitingOnTheInstall(t *testing.T) {
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	installing := newInstallation(func(ctx context.Context) (string, func(), error) {
		<-ctx.Done()
		return "", nil, ctx.Err()
	})
	t.Cleanup(installing.Close)
	app := serveLoopback(t, testApp())
	manager, err := NewManager(Config{
		Network: offNetwork,
		DB:      testdb.Open(t), Runner: runner, GuardianRuntimeRoot: t.TempDir(), StateRoot: t.TempDir(),
		Browsers: installing, Previews: &fakePreviews{status: preview.Status{State: preview.StateReady, URL: app + "/"}},
		Showcases: fakeShowcases{}, Owners: &fakeOwners{}, IdleTimeout: time.Hour, ShowcaseOrigin: app,
		Now: time.Now, NewID: func() string { return "browser_1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = manager.Act(t.Context(), Call{Owner: attempt("attempt_1"), Scope: RunScope("run_1"), Tool: agenttools.PageOpen, Input: json.RawMessage(`{}`)})
	}()
	time.Sleep(200 * time.Millisecond)
	closed := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		closed <- manager.Close(ctx)
	}()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited behind a call waiting on the install")
	}
}

// A screenshot shows the model a JPEG of the very capture Kingdom keeps as a
// lossless PNG, and names the page and what it shows; it takes no snapshot.
func TestScreenshotGivesTheModelAnImageAndKeepsTheCapture(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]string{"path": "/about"})
	shot, err := f.call(t, "attempt_1", agenttools.PageScreenshot, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shot.Text, `Screenshot of the run's app at /about titled "About": the viewport, 1280×800.`) || strings.Contains(shot.Text, "Snapshot:") {
		t.Fatalf("screenshot text:\n%s", shot.Text)
	}
	if shot.Capture == nil || shot.Capture.Width != 1280 || shot.Capture.Height != 800 || shot.Capture.Address != f.app+"/about" || shot.Capture.Title != "About" {
		t.Fatalf("capture %+v", shot.Capture)
	}
	captured, err := png.Decode(bytes.NewReader(shot.Capture.PNG))
	if err != nil || captured.Bounds().Dx() != 1280 {
		t.Fatalf("the capture is not the PNG of the viewport: %v", err)
	}
	seen, err := jpeg.Decode(bytes.NewReader(shot.Image))
	if err != nil || seen.Bounds().Size() != captured.Bounds().Size() {
		t.Fatalf("the model's image is not the capture as a JPEG: %v", err)
	}
	full, err := f.call(t, "attempt_1", agenttools.PageScreenshot, map[string]any{"fullPage": true})
	if err != nil || !strings.Contains(full.Text, ": the full page, 1280×") {
		t.Fatalf("full page: %v\n%s", err, full.Text)
	}
	if _, err := f.call(t, "attempt_1", agenttools.PageScreenshot, map[string]any{"fullPage": true, "ref": "e1"}); err == nil {
		t.Fatal("a full-page element screenshot was taken")
	}
}

type missingLibraries struct{}

func (missingLibraries) Executable(context.Context) (string, error) { return "", errors.New("unused") }

func (missingLibraries) State() (InstallState, error) {
	return InstallFailed, installError(&browserinstall.MissingLibrariesError{Libraries: []string{"libnss3.so"}, Command: "sudo apt-get install -y libnss3"})
}

// A browser that could not be installed says why, and gives the command that
// installs what is missing, so people can fix it.
func TestStatusGivesTheFixForMissingLibraries(t *testing.T) {
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(Config{
		Network: offNetwork,
		DB:      testdb.Open(t), Runner: runner, GuardianRuntimeRoot: t.TempDir(), StateRoot: t.TempDir(),
		Browsers: missingLibraries{}, Previews: &fakePreviews{}, Showcases: fakeShowcases{}, Owners: &fakeOwners{},
		IdleTimeout: time.Hour, ShowcaseOrigin: "http://localhost:47101", Now: time.Now, NewID: func() string { return "browser_1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	status := manager.Status("run_1")
	if status.Install != InstallFailed || !strings.Contains(status.Problem, "libnss3.so") || status.Fix != "sudo apt-get install -y libnss3" {
		t.Fatalf("status %+v", status)
	}
}

// offNetwork keeps a test browser to Kingdom's own addresses.
func offNetwork(context.Context, Scope) (netaccess.Policy, error) {
	return netaccess.Policy{Level: netaccess.Off}, nil
}

// scopeOf is a run's browser, or none for a call on the page the owner has
// open.
func scopeOf(runID string) Scope {
	if runID == "" {
		return Scope{}
	}
	return RunScope(runID)
}

// The planner opens web pages in its session's own browser, under the
// session's Internet Access, and opens a run's app only with run_open.
func TestPlannerOpensWebPagesInItsOwnBrowser(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	planner := Owner{Kind: OwnerPlanner, ID: "turn_1"}
	call := func(input any) (Result, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return f.manager.Act(t.Context(), Call{Owner: planner, Scope: PlanningScope("session_1"), Tool: agenttools.PageOpen, Input: raw})
	}
	if _, err := call(map[string]string{"path": "/"}); err == nil || !strings.Contains(err.Error(), "run_open") {
		t.Fatalf("a path in the planner's own browser: %v", err)
	}
	// The fixture's browsers are Off, so a web address is refused by name:
	// a plain http refusal is a page, which the call reports.
	result, err := call(map[string]string{"url": "http://example.com/"})
	if err != nil || !strings.Contains(result.Text, "Kingdom refused example.com:80: Internet Access is Off") {
		t.Fatalf("a web page under Off: %v\n%s", err, result.Text)
	}
	if f.manager.browsers[PlanningScope("session_1")] == nil {
		t.Fatal("the planner's call did not use its session's browser")
	}
	// Opening a run's page moves the turn's one page there, and a web page
	// moves it back; each move releases the tab it left.
	if _, err := f.callAs(t, planner, "run_1", agenttools.PageOpen, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if tabs := len(f.manager.browsers[PlanningScope("session_1")].tabs); tabs != 0 || len(f.manager.browsers[RunScope("run_1")].tabs) != 1 {
		t.Fatalf("after run_open: %d tabs left in the session's browser", tabs)
	}
	if _, err := call(map[string]string{"url": "http://example.com/"}); err != nil {
		t.Fatal(err)
	}
	if tabs := len(f.manager.browsers[RunScope("run_1")].tabs); tabs != 0 {
		t.Fatalf("after a web page: %d tabs left in the run's browser", tabs)
	}
	if snapshot, err := f.callAs(t, planner, "", agenttools.PageSnapshot, map[string]any{}); err != nil || !strings.Contains(snapshot.Text, "Kingdom refused example.com") {
		t.Fatalf("the turn's page after moving back: %v\n%s", err, snapshot.Text)
	}
}
