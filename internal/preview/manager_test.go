//go:build darwin || linux

package preview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kingdom/internal/foldergate"
	"kingdom/internal/processguardian"
	"kingdom/internal/testutil/testdb"
)

func TestMain(m *testing.M) {
	if code, handled := processguardian.DispatchHiddenMode(os.Args); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// testServer is a dev server stand-in, run as ./server MODE.
const testServer = `package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	switch os.Args[1] {
	case "install":
		if err := os.WriteFile("source.txt", []byte("changed"), 0o644); err == nil {
			fmt.Println("wrote a source file")
		}
		os.MkdirAll("node_modules", 0o755)
		log, err := os.OpenFile("node_modules/installs.txt", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Println("install:", err)
			os.Exit(1)
		}
		fmt.Fprintln(log, "installed")
		log.Close()
		fmt.Println("installed")
		return
	case "install-fail":
		fmt.Println("no registry")
		os.Exit(2)
	case "exit":
		fmt.Println("boom")
		os.Exit(3)
	case "silent":
		fmt.Println("thinking")
		time.Sleep(time.Hour)
	}
	listener, err := net.Listen("tcp", "localhost:"+os.Getenv("PORT"))
	if err != nil {
		fmt.Println("listen:", err)
		os.Exit(1)
	}
	fmt.Println("listening as", os.Getenv("GREETING"))
	http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><html><head><title>App</title></head><body>"+os.Getenv("GREETING")+"</body></html>")
		case "/stream":
			fmt.Fprintln(w, "first")
			w.(http.Flusher).Flush()
			time.Sleep(3 * time.Second)
			fmt.Fprintln(w, "second")
		case "/socket":
			// An echoing upgrade, as a dev server's HMR socket is.
			conn, buffered, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			fmt.Fprint(buffered, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
			buffered.Flush()
			line, err := buffered.ReadString('\n')
			for err == nil {
				fmt.Fprint(buffered, line)
				buffered.Flush()
				line, err = buffered.ReadString('\n')
			}
		default:
			fmt.Fprint(w, os.Getenv("GREETING"))
		}
	}))
}
`

// testUIOrigin is the Kingdom UI the tests' previews report to.
const testUIOrigin = "http://127.0.0.1:47100"

type testRuns struct {
	folder string
	ended  atomic.Bool
	// endedChecks counts the questions whether a run ended.
	endedChecks atomic.Int64
}

func (r *testRuns) Folder(context.Context, string) (string, error) { return r.folder, nil }
func (r *testRuns) Ended(context.Context, string) (bool, error) {
	r.endedChecks.Add(1)
	return r.ended.Load(), nil
}

// testSandboxes give servers and installs the bare sandbox, offline, and
// keep installs apart from commands through real gates.
type testSandboxes struct{ gates *foldergate.Gates }

func (testSandboxes) ServerSandbox(_ context.Context, workspace, _, scratch, home string) (processguardian.SandboxSpec, error) {
	return processguardian.SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home}, nil
}

func (testSandboxes) SetupSandbox(_ context.Context, _, workspace, _, scratch, home string) (processguardian.SandboxSpec, func(processguardian.Result), error) {
	return processguardian.SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home}, nil, nil
}

func (s testSandboxes) HoldFolder(ctx context.Context, folder string) (func(), error) {
	return s.gates.Hold(ctx, folder)
}

type previewFixture struct {
	manager *Manager
	db      *sql.DB
	runs    *testRuns
	state   string
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// newPreviewFixture serves a run whose folder holds the test server and a
// kingdom.yaml that runs it in mode.
func newPreviewFixture(t *testing.T, declaration string) *previewFixture {
	t.Helper()
	folder := resolvedTempDir(t)
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte(testServer), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", filepath.Join(folder, "server"), source)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the test server: %v\n%s", err, output)
	}
	if err := os.WriteFile(filepath.Join(folder, DeclarationFile), []byte(declaration), 0o644); err != nil {
		t.Fatal(err)
	}
	guardians := resolvedTempDir(t)
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: guardians, CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(t.Context()); err != nil {
		if runtime.GOOS == "darwin" || os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") == "1" {
			t.Fatal(err)
		}
		t.Skipf("native sandbox is unavailable: %v", err)
	}
	db := testdb.Open(t)
	runs := &testRuns{folder: folder}
	var ids atomic.Int64
	state := resolvedTempDir(t)
	manager, err := NewManager(Config{
		DB: db, Runner: runner, Sandboxes: testSandboxes{gates: foldergate.New()}, Runs: runs,
		StateRoot: state, LogRoot: resolvedTempDir(t), GuardianRuntimeRoot: guardians,
		IdleTimeout: time.Hour, UIOrigin: testUIOrigin, Now: time.Now, NewID: func() string { return fmt.Sprintf("preview_%d", ids.Add(1)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return &previewFixture{manager: manager, db: db, runs: runs, state: state}
}

func serveDeclaration(mode, extra string) string {
	return "preview:\n  command: ./server " + mode + "\n  env:\n    GREETING: hello\n" + extra
}

// waitFor follows the run's preview until it is in state, and returns that
// status.
func (f *previewFixture) waitFor(t *testing.T, state State) Status {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		status := f.manager.Status("run_1")
		if status.State == state {
			return status
		}
		select {
		case <-deadline:
			t.Fatalf("preview is %+v, waiting for %s", status, state)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func get(t *testing.T, url string) string {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return string(body)
}

func (f *previewFixture) openRecords(t *testing.T) int {
	t.Helper()
	var open int
	if err := f.db.QueryRow(`SELECT count(*) FROM preview_service_instances WHERE quiescent_at IS NULL`).Scan(&open); err != nil {
		t.Fatal(err)
	}
	return open
}

func TestPreviewServesUntilStoppedWithProof(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	status, err := f.manager.Start(t.Context(), "run_1")
	if err != nil || status.State != StateStarting || !strings.HasPrefix(status.URL, "http://localhost:") {
		t.Fatalf("start: %+v, %v", status, err)
	}
	ready := f.waitFor(t, StateReady)
	if body := get(t, ready.URL); body != "hello" {
		t.Fatalf("the preview answered %q", body)
	}
	if !slices.Contains(ready.Output, "listening as hello") {
		t.Fatalf("output %q", ready.Output)
	}
	if f.openRecords(t) != 1 {
		t.Fatal("the running server is not recorded")
	}
	stopped, err := f.manager.Stop(t.Context(), "run_1")
	if err != nil || stopped.State != StateStopped || stopped.URL != ready.URL {
		t.Fatalf("stop: %+v, %v", stopped, err)
	}
	var basis string
	if err := f.db.QueryRow(`SELECT quiescence_basis FROM preview_service_instances`).Scan(&basis); err != nil || basis != "guardian" {
		t.Fatalf("closure %q, %v", basis, err)
	}
	if entries, err := os.ReadDir(f.state); err != nil || len(entries) != 0 {
		t.Fatalf("server folders left: %v, %v", entries, err)
	}
}

func TestPreviewCrashKeepsItsOutputAndReason(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("exit", ""))
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	crashed := f.waitFor(t, StateCrashed)
	if crashed.Reason != "the server exited with status 3" || !slices.Contains(crashed.Output, "boom") {
		t.Fatalf("crash %+v", crashed)
	}
}

// A finished run's preview that crashes keeps saying why after the sweep,
// though it lets go of its port: the crash is all anyone can learn from.
func TestEndedRunsCrashedPreviewKeepsItsReasonAfterTheSweep(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("exit", ""))
	f.runs.ended.Store(true)
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateCrashed)
	if err := f.manager.StopEndedRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	status := f.manager.Status("run_1")
	if status.State != StateCrashed || status.Reason != "the server exited with status 3" || !slices.Contains(status.Output, "boom") {
		t.Fatalf("after the sweep: %+v", status)
	}
	if status.URL != "" {
		t.Fatalf("the crashed preview kept its address %s", status.URL)
	}
	if _, err := os.Stat(f.manager.logFolder("run_1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the crashed preview's log stayed: %v", err)
	}
	// Once let go of, the sweep leaves it alone.
	checks := f.runs.endedChecks.Load()
	if err := f.manager.StopEndedRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	if again := f.runs.endedChecks.Load(); again != checks {
		t.Fatalf("the sweep asked about the let-go preview again: %d checks, was %d", again, checks)
	}
}

func TestPreviewThatNeverAnswersIsStopped(t *testing.T) {
	// Three seconds: macOS checks a freshly built binary on its first run,
	// which can take a second before the server prints anything.
	f := newPreviewFixture(t, serveDeclaration("silent", "  start_timeout: 3\n"))
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	crashed := f.waitFor(t, StateCrashed)
	if !strings.Contains(crashed.Reason, "did not answer") || !slices.Contains(crashed.Output, "thinking") {
		t.Fatalf("crash %+v", crashed)
	}
	if f.openRecords(t) != 0 {
		t.Fatal("the stopped server's record is open")
	}
}

func TestPreviewRestartKeepsItsPort(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	first := f.waitFor(t, StateReady)
	if _, err := f.manager.Restart(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	second := f.waitFor(t, StateReady)
	if second.URL != first.URL || get(t, second.URL) != "hello" {
		t.Fatalf("restart moved the preview from %s to %s", first.URL, second.URL)
	}
}

func TestPreviewPausesWithoutViewersAndResumesOnTheSamePort(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	f.manager.cfg.IdleTimeout = 300 * time.Millisecond
	_, events, unsubscribe, err := f.manager.Subscribe("run_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	ready := f.waitFor(t, StateReady)
	time.Sleep(600 * time.Millisecond)
	if status := f.manager.Status("run_1"); status.State != StateReady {
		t.Fatalf("a viewed preview paused: %+v", status)
	}
	sawLine := false
	for len(events) > 0 {
		if event := <-events; event.Line == "listening as hello" {
			sawLine = true
		}
	}
	if !sawLine {
		t.Fatal("the viewer missed the server's output")
	}
	unsubscribe()
	paused := f.waitFor(t, StatePaused)
	if !strings.Contains(paused.Reason, "no one viewed it") {
		t.Fatalf("pause %+v", paused)
	}
	// A viewer comes back and starts it again.
	_, _, unsubscribe, err = f.manager.Subscribe("run_1")
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	if resumed := f.waitFor(t, StateReady); resumed.URL != ready.URL {
		t.Fatalf("resumed on %s, was %s", resumed.URL, ready.URL)
	}
}

func TestPreviewStopsWhenItsRunEnds(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	_, _, unsubscribe, err := f.manager.Subscribe("run_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
	if err := f.manager.StopEndedRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := f.manager.Status("run_1"); status.State != StateReady {
		t.Fatalf("the preview of an active run stopped: %+v", status)
	}
	f.runs.ended.Store(true)
	if err := f.manager.StopEndedRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stopped := f.manager.Status("run_1"); stopped.State != StateStopped || stopped.Reason != "the run ended" {
		t.Fatalf("after the run ended: %+v", stopped)
	}
	// A finished run's preview may be started; it runs until no one views it.
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
	if err := f.manager.StopEndedRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := f.manager.Status("run_1"); status.State != StateReady {
		t.Fatalf("a preview started after the run ended was stopped: %+v", status)
	}
	// Once it no longer runs and no one views it, the ended run's preview
	// lets go of its port.
	if _, err := f.manager.Stop(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	unsubscribe()
	if err := f.manager.StopEndedRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.manager.mu.Lock()
	_, kept := f.manager.previews["run_1"]
	f.manager.mu.Unlock()
	if kept {
		t.Fatal("the ended run's idle preview was kept")
	}
}

// insertUnchecked writes rows that refer to a run this test never creates.
func insertUnchecked(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), "PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "PRAGMA foreign_keys = ON") }()
	if _, err := conn.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

// A run's folder that is being removed or replaced gets no preview.
func TestPreviewDoesNotStartWhileItsFolderGoes(t *testing.T) {
	for name, statement := range map[string]string{
		"worktree cleanup": `INSERT INTO run_worktrees(run_id,repo_common_dir,main_worktree_root,project_relpath,worktree_name,seed_commit_oid,state,created_at,last_used_at,cleanup_owner) VALUES('run_1','/r','/m','.','w','oid','cleanup_pending','t','t','sweeper')`,
		"quarantine":       `INSERT INTO run_execution_targets(run_id,target_mode,source_root,execution_root,publish_root,state,created_at,updated_at) VALUES('run_1','direct','/s','/e','/p','unknown','t','t')`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newPreviewFixture(t, serveDeclaration("serve", ""))
			insertUnchecked(t, f.db, statement)
			var cannotStart *StartError
			if _, err := f.manager.Start(t.Context(), "run_1"); !errors.As(err, &cannotStart) || !errors.Is(err, errFolderUnavailable) {
				t.Fatalf("start: %v", err)
			}
			if f.openRecords(t) != 0 {
				t.Fatal("a preview was recorded")
			}
		})
	}
}

// A pause the idle timer of an earlier server asked for leaves a restarted
// server running.
func TestPreviewStaleIdleTimerDoesNotPauseARestart(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
	p, _ := f.manager.preview("run_1")
	p.mu.Lock()
	stale := p.idle
	p.mu.Unlock()
	if _, err := f.manager.Restart(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
	f.manager.pause(p, stale)
	if status := f.manager.Status("run_1"); status.State != StateReady {
		t.Fatalf("a stale idle timer paused the restarted preview: %+v", status)
	}
}

// After a Kingdom crash, a server whose process is gone is closed by its
// proven absence, and folders no open record names are removed.
func TestPreviewRecoveryClosesStoppedServers(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	gone := exec.Command("/bin/sh", "-c", "exit 0")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	ownership := fmt.Sprintf(`{"GuardID":"guard_old","ChildPID":%d,"TreeID":%d,"ChildIdentityToken":"1:1","TreeIdentityToken":"1:1"}`, gone.Process.Pid, gone.Process.Pid)
	leftover := filepath.Join(f.state, "preview_old")
	stray := filepath.Join(f.state, "preview_stray")
	for _, folder := range []string{leftover, stray} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`INSERT INTO preview_service_instances(instance_id,run_id,guard_id,ownership_json,state_dir,started_at) VALUES('preview_old','run_old','guard_old',?,?,'2026-12-27T12:00:00Z')`, ownership, leftover); err != nil {
		t.Fatal(err)
	}
	unproven, err := f.manager.Recover(t.Context())
	if err != nil || unproven != 0 {
		t.Fatalf("recover: %d unproven, %v", unproven, err)
	}
	var basis string
	if err := f.db.QueryRow(`SELECT quiescence_basis FROM preview_service_instances WHERE instance_id='preview_old'`).Scan(&basis); err != nil || basis != "absence" {
		t.Fatalf("closure %q, %v", basis, err)
	}
	for _, folder := range []string{leftover, stray} {
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Fatalf("%s was kept: %v", folder, err)
		}
	}
}
