package orchestration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/processguardian"
	"kingdom/internal/testutil/testdb"
)

func TestTickSweepReleasesTheHomesOfEndedRunsOnly(t *testing.T) {
	db := testdb.Open(t)
	now := "2026-12-26T10:00:00Z"
	mustExec(t, db, `INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('wo', 'homes', 'text', '{}', '`+now+`')`)
	mustExec(t, db, `INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wfdef', 'work-order-v1', '1', '{}', '`+now+`')`)
	statuses := map[string]string{"run_live": "running", "run_waiting": "pending", "run_done": "succeeded", "run_failed": "failed", "run_cancelled": "cancelled"}
	for run, status := range statuses {
		mustExec(t, db, `INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES (?, NULL, 'wo', 'wfdef', ?, 'approved', 1, ?, ?)`, run, status, now, now)
	}
	runtimeRoot := t.TempDir()
	homes, err := processguardian.ProjectRunHomes(runtimeRoot, filepath.Join(t.TempDir(), "homes"))
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, run := range []string{"run_live", "run_waiting", "run_done", "run_failed", "run_cancelled", "run_deleted"} {
		home, err := processguardian.HoldRunHome(runtimeRoot, homes, run, "request-"+run, nil)
		if err != nil {
			t.Fatal(err)
		}
		// The run's request has ended; only the run still holds its home.
		if err := processguardian.ReleaseShellScratch(t.Context(), runtimeRoot, "request-"+run); err != nil {
			t.Fatal(err)
		}
		paths[run] = home
	}
	// A record a crash cut short must not stop the sweep.
	corrupt := filepath.Join(runtimeRoot, "provider-process-guards", "shell-directories", "runs", strings.Repeat("ab", 32)+".json")
	if err := os.WriteFile(corrupt, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	loop := &orchestrationLoop{db: db, guardianRuntimeRoot: runtimeRoot}
	loop.releaseEndedRunHomes(t.Context())
	loop.runHomeReleaseWork.Wait()
	for run, home := range paths {
		_, err := os.Stat(home)
		kept := run == "run_live" || run == "run_waiting"
		if kept && err != nil {
			t.Errorf("%s lost its home while it is live: %v", run, err)
		}
		if !kept && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s kept its home after it ended: %v", run, err)
		}
	}
}
