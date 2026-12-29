package runlook

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"kingdom/internal/captures"
	"kingdom/internal/preview"
	"kingdom/internal/testutil/testdb"
)

type fakePreviews map[string]preview.State

func (p fakePreviews) Declared(_ context.Context, runID string) (bool, error) {
	_, ok := p[runID]
	return ok, nil
}

func (p fakePreviews) Status(runID string) preview.Status { return preview.Status{State: p[runID]} }

func exec(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.Exec(statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// seedRun adds a run created minutes after the first, with its work order.
func seedRun(t *testing.T, db *sql.DB, id, title, status string, minutes int) {
	t.Helper()
	at := time.Date(2026, 12, 29, 18, minutes, 0, 0, time.UTC).Format(time.RFC3339Nano)
	exec(t, db, `INSERT INTO work_orders(work_order_id,work_order_title,work_order_text,metadata_json,created_at) VALUES(?,?,'Text','{}',?)`, "wo_"+id, title, at)
	exec(t, db, `INSERT INTO workflow_runs(run_id,work_order_id,workflow_definition_id,run_status,plan_state,created_at,updated_at) VALUES(?,?,'workflow',?,'approved',?,?)`, id, "wo_"+id, status, at, at)
	exec(t, db, `UPDATE run_activity SET last_activity_at=? WHERE run_id=?`, at, id)
}

func pngOf(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// seedCaptures keeps screenshots of a run as page_screenshot calls would.
// Their calls' grants are another package's concern, so the rows go in with
// foreign keys off on the test's one connection.
func seedCaptures(t *testing.T, db *sql.DB, runID string, takers ...captures.Taker) {
	t.Helper()
	exec(t, db, `PRAGMA foreign_keys = OFF`)
	defer exec(t, db, `PRAGMA foreign_keys = ON`)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i, taker := range takers {
		shot := captures.Shot{GrantID: fmt.Sprintf("grant_%s_%d", runID, i), RunID: runID, Taker: taker, MessageID: "m", CallID: fmt.Sprintf("c%d", i),
			Address: "http://localhost:51182/", Title: "Stillpoint", Width: 390, Height: 844, PNG: pngOf(t, 390, 844)}
		if _, err := captures.Record(t.Context(), tx, shot, time.Date(2026, 12, 29, 19, i, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T) *sql.DB {
	t.Helper()
	db := testdb.Open(t)
	exec(t, db, `INSERT INTO workflow_definitions(workflow_definition_id,workflow_name,workflow_version,definition_json,created_at) VALUES('workflow','workflow','1','{}','2026-12-29T18:00:00Z')`)
	exec(t, db, `INSERT INTO roles(role_id,display_name,can_spawn,created_at) VALUES('reviewer','Reviewer',0,'2026-12-29T18:00:00Z')`)
	exec(t, db, `INSERT INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent','reviewer','busy',0,'2026-12-29T18:00:00Z','2026-12-29T18:00:00Z')`)
	exec(t, db, `INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session','Plan','custom','active','ready','/project','{}','2026-12-29T18:00:00Z','2026-12-29T18:00:00Z')`)
	exec(t, db, `INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,created_at) VALUES('turn','acp','session','reply','running','{}','2026-12-29T18:00:00Z')`)
	return db
}

// The list names each run with its state and times, says whether it has a
// Live App, lists its newest screenshots with who took them, and names its
// showcases; it says when it leaves runs out.
func TestListDescribesTheNewestRuns(t *testing.T) {
	db := newFixture(t)
	seedRun(t, db, "run_old", "Old Work", "failed", 0)
	seedRun(t, db, "run_new", "Pomodoro Shortcuts", "succeeded", 5)
	exec(t, db, `INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES('node','run_new','review',1,1,'succeeded','reviewer','agent')`)
	exec(t, db, `INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,created_at,updated_at) VALUES('attempt','run_new','node','committed_success','server_response','2026-12-29T18:05:00Z','2026-12-29T18:05:00Z')`)
	takers := []captures.Taker{{PlanningSessionID: "session", PlanningOperationID: "turn"}}
	for range maxScreenshots {
		takers = append(takers, captures.Taker{AttemptID: "attempt"})
	}
	seedCaptures(t, db, "run_new", takers...)
	exec(t, db, `INSERT INTO showcases(showcase_id,run_id,title,created_at) VALUES('shc','run_new','Mockup','2026-12-29T18:06:00Z')`)
	looker := New(db, fakePreviews{"run_new": preview.StateStopped})

	list, err := looker.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"The project's runs, newest first:",
		"Run run_new: \"Pomodoro Shortcuts\"\n  State: succeeded. Started 2026-12-29 18:05 UTC, last activity 2026-12-29 18:05 UTC.",
		"Live App: stopped; page_open with this run's ID starts it",
		"Screenshots: the 5 newest of 6:",
		"\"Stillpoint\", 390×844, by the reviewer at 2026-12-29 19:05 UTC",
		"Showcases: \"Mockup\"",
		"Run run_old: \"Old Work\"\n  State: failed.",
		"Live App: none",
	} {
		if !strings.Contains(list, want) {
			t.Fatalf("the list lacks %q:\n%s", want, list)
		}
	}
	if strings.Index(list, "run_new") > strings.Index(list, "run_old") {
		t.Fatalf("the newest run is not first:\n%s", list)
	}
	if strings.Contains(list, "by the planner") {
		t.Fatalf("the oldest screenshot was listed past the limit:\n%s", list)
	}

	for i := range maxRuns {
		seedRun(t, db, fmt.Sprintf("run_more_%02d", i), "More", "running", 10+i)
	}
	if list, err := looker.List(t.Context()); err != nil || !strings.HasPrefix(list, "The project's 20 newest runs of 22, newest first:") {
		t.Fatalf("a long list: %v\n%s", err, list)
	}
}

func TestListWithoutRuns(t *testing.T) {
	looker := New(newFixture(t), fakePreviews{})
	if list, err := looker.List(t.Context()); err != nil || list != "The project has no runs yet." {
		t.Fatalf("%q, %v", list, err)
	}
}

// A screenshot comes back as the smaller JPEG a model sees, with a line on
// what it shows; an unknown one says where screenshots are listed.
func TestScreenshotShowsTheModelTheCapture(t *testing.T) {
	db := newFixture(t)
	seedRun(t, db, "run_1", "Work", "succeeded", 0)
	seedCaptures(t, db, "run_1", captures.Taker{PlanningSessionID: "session", PlanningOperationID: "turn"})
	kept, err := captures.NewStore(db).ForPlanningSession(t.Context(), "session")
	if err != nil || len(kept) != 1 {
		t.Fatalf("the planner's captures %v, %v", kept, err)
	}
	looker := New(db, fakePreviews{})
	text, jpeg, err := looker.Screenshot(t.Context(), kept[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "Screenshot "+kept[0].ID+" of run run_1: \"Stillpoint\" at http://localhost:51182/, 390×844") || !bytes.HasPrefix(jpeg, []byte{0xff, 0xd8}) {
		t.Fatalf("%q, %d bytes", text, len(jpeg))
	}
	if _, _, err := looker.Screenshot(t.Context(), "cap_missing"); err == nil || !strings.Contains(err.Error(), "run_list lists") {
		t.Fatalf("an unknown screenshot: %v", err)
	}
}

// A planning session's views name each run it looked at once, the latest
// first.
func TestViewsAreTheRunsASessionLookedAt(t *testing.T) {
	db := newFixture(t)
	seedRun(t, db, "run_1", "First", "succeeded", 0)
	seedRun(t, db, "run_2", "Second", "running", 1)
	looker := New(db, fakePreviews{})
	if err := looker.Exists(t.Context(), "run_missing"); !errors.Is(err, ErrNoRun) {
		t.Fatalf("an unknown run: %v", err)
	}
	for i, runID := range []string{"run_1", "run_2", "run_1"} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := RecordView(t.Context(), tx, "session", runID, time.Date(2026, 12, 29, 20, i, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	views, err := Views(t.Context(), db, "session")
	if err != nil || len(views) != 2 || views[0].RunID != "run_1" || views[0].Title != "First" || views[1].RunID != "run_2" {
		t.Fatalf("views %+v, %v", views, err)
	}
}
