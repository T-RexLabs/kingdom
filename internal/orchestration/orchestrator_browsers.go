package orchestration

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"kingdom/internal/agentbrowser"
	"kingdom/internal/processguardian"
	"kingdom/internal/showcase"
)

const (
	// browserIdleTimeout is how long a run's browser runs with no page call.
	browserIdleTimeout  = 5 * time.Minute
	browserCancelGrace  = 5 * time.Second
	browserCancelForce  = 5 * time.Second
	browserSweepTimeout = 2 * time.Minute
)

// newBrowserManager keeps browsers' guardians under the runtime folder, out of
// the sandbox's reach, and each browser's profile, home and scratch in the
// user's cache folder, in a folder of this project's own so one project's
// recovery never touches another's.
func newBrowserManager(db *sql.DB, runtimeRoot string, browsers agentbrowser.Executables, showcaseOrigin string, o *orchestrationLoop) (*agentbrowser.Manager, error) {
	root, err := filepath.Abs(filepath.Join(runtimeRoot, "browsers"))
	if err != nil {
		return nil, err
	}
	guardians := filepath.Join(root, "guardians")
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: guardians, CancelGrace: browserCancelGrace, CancelForce: browserCancelForce})
	if err != nil {
		return nil, fmt.Errorf("initialize the browser guardian: %w", err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("find the user cache folder for browsers: %w", err)
	}
	project := sha256.Sum256([]byte(root))
	return agentbrowser.NewManager(agentbrowser.Config{
		DB: db, Runner: runner, GuardianRuntimeRoot: guardians,
		StateRoot:      filepath.Join(cache, "kingdom", "browsers", hex.EncodeToString(project[:8])),
		Browsers:       browsers,
		Previews:       o.previews,
		Showcases:      showcase.NewStore(db),
		Runs:           browserRuns{o},
		IdleTimeout:    browserIdleTimeout,
		ShowcaseOrigin: showcaseOrigin,
		Now:            time.Now,
		NewID:          func() string { return "browser_" + rand.Text() },
	})
}

// browserRuns tells the browser manager whether runs and attempts go on.
type browserRuns struct{ o *orchestrationLoop }

func (r browserRuns) Ended(ctx context.Context, runID string) (bool, error) {
	return r.o.runEnded(ctx, runID)
}

func (r browserRuns) AttemptActive(ctx context.Context, attemptID string) (bool, error) {
	var active bool
	err := r.o.db.QueryRowContext(ctx, `SELECT state IN ('queued', 'starting', 'running') FROM attempt_executions WHERE attempt_id = ?`, attemptID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return active, err
}

// sweepBrowsers closes, in the background, the tabs of attempts that ended
// and the browsers no agent uses or whose runs ended. One sweep runs at a
// time and none outlives the dispatch loop.
func (o *orchestrationLoop) sweepBrowsers(ctx context.Context) {
	if o.browsers == nil || !o.browserSweep.CompareAndSwap(false, true) {
		return
	}
	o.browserSweepWork.Add(1)
	go func() {
		defer o.browserSweepWork.Done()
		defer o.browserSweep.Store(false)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), browserSweepTimeout)
		defer cancel()
		if err := o.browsers.Sweep(ctx); err != nil {
			slog.Warn("closing the browsers of ended attempts deferred", "error", err)
		}
	}()
}

// recoverBrowsers closes the records of browsers proven stopped since an
// earlier process started them.
func (o *orchestrationLoop) recoverBrowsers(ctx context.Context) error {
	if o.browsers == nil {
		return nil
	}
	unproven, err := o.browsers.Recover(ctx)
	if unproven > 0 {
		slog.Warn("browsers from an earlier process are not yet proven stopped", "count", unproven)
	}
	return err
}
