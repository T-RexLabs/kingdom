// Package runlook gives the planner its look at the project's runs: a list of
// them with what each has to look at, and their screenshots as its model sees
// them. The planner opens a run's pages with the page tools.
package runlook

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"kingdom/internal/captures"
	"kingdom/internal/preview"
	"kingdom/internal/state"
)

// Limits of the list, so it fits in what the planner reads in one result.
const (
	maxRuns        = 20
	maxScreenshots = 5
)

// Previews say whether runs have a Live App and how it is.
type Previews interface {
	Declared(ctx context.Context, runID string) (bool, error)
	Status(runID string) preview.Status
}

// Looker reads the project's runs for the planner.
type Looker struct {
	db       *sql.DB
	previews Previews
	captures *captures.Store
}

func New(db *sql.DB, previews Previews) *Looker {
	return &Looker{db: db, previews: previews, captures: captures.NewStore(db)}
}

// ErrNoRun means the project has no run with that ID.
var ErrNoRun = errors.New("the project has no run with that ID; run_list lists them")

// Exists returns ErrNoRun unless the project has the run.
func (l *Looker) Exists(ctx context.Context, runID string) error {
	var found int
	err := l.db.QueryRowContext(ctx, `SELECT 1 FROM workflow_runs WHERE run_id = ?`, runID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoRun
	}
	return err
}

type run struct {
	id, title, state, started, lastActivity string
}

// List describes the project's newest runs: each one's state and times,
// its Live App, its newest screenshots and its showcases.
func (l *Looker) List(ctx context.Context) (string, error) {
	var total int
	if err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM workflow_runs`).Scan(&total); err != nil {
		return "", err
	}
	if total == 0 {
		return "The project has no runs yet.", nil
	}
	runs, err := l.newestRuns(ctx)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	if total > len(runs) {
		fmt.Fprintf(&out, "The project's %d newest runs of %d, newest first:\n", len(runs), total)
	} else {
		out.WriteString("The project's runs, newest first:\n")
	}
	for _, r := range runs {
		if err := l.describe(ctx, &out, r); err != nil {
			return "", err
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func (l *Looker) newestRuns(ctx context.Context) ([]run, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT wr.run_id, d.work_order_title, wr.run_status, wr.plan_state, wr.awaiting_round_decision, wr.created_at, ra.last_activity_at
		FROM workflow_runs wr
		JOIN work_orders d ON d.work_order_id = wr.work_order_id
		JOIN run_activity ra ON ra.run_id = wr.run_id
		ORDER BY wr.created_at DESC, wr.run_id DESC LIMIT ?`, maxRuns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []run
	for rows.Next() {
		var r run
		var status, planState, awaitingRound string
		if err := rows.Scan(&r.id, &r.title, &status, &planState, &awaitingRound, &r.started, &r.lastActivity); err != nil {
			return nil, err
		}
		r.state = strings.ReplaceAll(state.DeriveRunDisplayState(status, planState, awaitingRound), "_", " ")
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func (l *Looker) describe(ctx context.Context, out *strings.Builder, r run) error {
	fmt.Fprintf(out, "\nRun %s: %s\n", r.id, strconv.Quote(r.title))
	fmt.Fprintf(out, "  State: %s. Started %s, last activity %s.\n", r.state, moment(r.started), moment(r.lastActivity))
	declared, err := l.previews.Declared(ctx, r.id)
	if err != nil {
		return err
	}
	if declared {
		fmt.Fprintf(out, "  Live App: %s; page_open with this run's ID starts it if it does not run.\n", l.previews.Status(r.id).State)
	} else {
		out.WriteString("  Live App: none; its folder declares no preview in kingdom.yaml, or is gone.\n")
	}
	if err := l.describeScreenshots(ctx, out, r.id); err != nil {
		return err
	}
	titles, err := l.showcaseTitles(ctx, r.id)
	if err != nil {
		return err
	}
	if len(titles) > 0 {
		fmt.Fprintf(out, "  Showcases: %s; page_open opens one by title.\n", strings.Join(titles, ", "))
	}
	return nil
}

// showcaseTitles are the run's showcases, quoted, oldest first.
func (l *Looker) showcaseTitles(ctx context.Context, runID string) ([]string, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT title FROM showcases WHERE run_id = ? ORDER BY rowid`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var titles []string
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			return nil, err
		}
		titles = append(titles, strconv.Quote(title))
	}
	return titles, rows.Err()
}

// describeScreenshots lists the run's newest screenshots, each with who took
// it, so the planner can view one with screenshot_view.
func (l *Looker) describeScreenshots(ctx context.Context, out *strings.Builder, runID string) error {
	var total int
	if err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM captures WHERE run_id = ?`, runID).Scan(&total); err != nil {
		return err
	}
	if total == 0 {
		return nil
	}
	rows, err := l.db.QueryContext(ctx, `SELECT c.capture_id, c.title, c.address, c.width, c.height, c.created_at, COALESCE(n.required_role, '')
		FROM captures c
		LEFT JOIN attempt_executions a ON a.attempt_id = c.attempt_id
		LEFT JOIN node_runs n ON n.node_run_id = a.node_run_id
		WHERE c.run_id = ? ORDER BY c.created_at DESC, c.capture_id DESC LIMIT ?`, runID, maxScreenshots)
	if err != nil {
		return err
	}
	defer rows.Close()
	if total > maxScreenshots {
		fmt.Fprintf(out, "  Screenshots: the %d newest of %d:\n", maxScreenshots, total)
	} else {
		out.WriteString("  Screenshots:\n")
	}
	for rows.Next() {
		var id, title, address, created, role string
		var width, height int
		if err := rows.Scan(&id, &title, &address, &width, &height, &created, &role); err != nil {
			return err
		}
		taker := "the " + role
		if role == "" {
			taker = "the planner"
		}
		name := strconv.Quote(title)
		if title == "" {
			name = address
		}
		fmt.Fprintf(out, "    %s: %s, %d×%d, by %s at %s\n", id, name, width, height, taker, moment(created))
	}
	return rows.Err()
}

// moment is a stored time to the minute, in UTC.
func moment(stamp string) string {
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return stamp
	}
	return at.UTC().Format("2006-01-02 15:04 UTC")
}

// Screenshot returns a run's stored screenshot as the planner's model sees
// it, with a line saying what it shows.
func (l *Looker) Screenshot(ctx context.Context, captureID string) (string, []byte, error) {
	capture, png, err := l.captures.Image(ctx, captureID)
	if errors.Is(err, captures.ErrNotFound) {
		return "", nil, fmt.Errorf("the project has no screenshot %q; run_list lists each run's newest", captureID)
	}
	if err != nil {
		return "", nil, err
	}
	image, err := captures.ModelImage(png)
	if err != nil {
		return "", nil, err
	}
	page := strconv.Quote(capture.Title)
	if capture.Title == "" {
		page = "the page"
	}
	return fmt.Sprintf("Screenshot %s of run %s: %s at %s, %d×%d, taken %s.", capture.ID, capture.RunID, page, capture.Address, capture.Width, capture.Height, moment(capture.CreatedAt)), image, nil
}

// RecordView notes in tx, the transaction of a planner's run_open receipt,
// that the planning session looked at the run.
func (l *Looker) RecordView(ctx context.Context, tx *sql.Tx, sessionID, runID string, now time.Time) error {
	return RecordView(ctx, tx, sessionID, runID, now)
}

// RecordView notes in tx that the planning session looked at the run.
func RecordView(ctx context.Context, tx *sql.Tx, sessionID, runID string, now time.Time) error {
	at := now.UTC().Format(time.RFC3339Nano)
	_, err := tx.ExecContext(ctx, `INSERT INTO planning_run_views(planning_session_id, run_id, first_viewed_at, last_viewed_at) VALUES(?, ?, ?, ?)
		ON CONFLICT(planning_session_id, run_id) DO UPDATE SET last_viewed_at = excluded.last_viewed_at`, sessionID, runID, at, at)
	return err
}

// View is a run a planning session looked at.
type View struct {
	RunID        string
	Title        string
	LastViewedAt string
}

// Views returns the runs a planning session looked at, the latest first.
func Views(ctx context.Context, db *sql.DB, sessionID string) ([]View, error) {
	rows, err := db.QueryContext(ctx, `SELECT v.run_id, d.work_order_title, v.last_viewed_at
		FROM planning_run_views v
		JOIN workflow_runs wr ON wr.run_id = v.run_id
		JOIN work_orders d ON d.work_order_id = wr.work_order_id
		WHERE v.planning_session_id = ? ORDER BY v.last_viewed_at DESC, v.run_id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	views := []View{}
	for rows.Next() {
		var v View
		if err := rows.Scan(&v.RunID, &v.Title, &v.LastViewedAt); err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, rows.Err()
}
