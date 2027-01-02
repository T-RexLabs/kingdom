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
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/netaccess"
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
func newBrowserManager(db *sql.DB, runtimeRoot string, browsers agentbrowser.Executables, showcaseOrigin string, kingdomPorts []int, o *orchestrationLoop) (*agentbrowser.Manager, error) {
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
		Owners:         browserOwners{o.db},
		IdleTimeout:    browserIdleTimeout,
		ShowcaseOrigin: showcaseOrigin,
		Network:        browserNetwork(providerrequest.NewAuthority(db, nil).WithKingdomPorts(kingdomPorts...)),
		Now:            time.Now,
		NewID:          func() string { return "browser_" + rand.Text() },
	})
}

// browserNetwork is what a browser's pages may reach: its run's Internet
// Access, or its planning session's, with the Allowed Hosts.
func browserNetwork(authority *providerrequest.Authority) func(context.Context, agentbrowser.Scope) (netaccess.Policy, error) {
	return func(ctx context.Context, scope agentbrowser.Scope) (netaccess.Policy, error) {
		if scope.RunID != "" {
			return authority.RunNetwork(ctx, scope.RunID)
		}
		return authority.PlanningNetwork(ctx, scope.PlanningSessionID)
	}
}

// browserOwners tells the browser manager whether attempts and planner turns
// go on.
type browserOwners struct{ db *sql.DB }

func (o browserOwners) Active(ctx context.Context, owner agentbrowser.Owner) (bool, error) {
	query := `SELECT state IN ('queued', 'starting', 'running') FROM attempt_executions WHERE attempt_id = ?`
	if owner.Kind == agentbrowser.OwnerPlanner {
		query = `SELECT status IN ('queued', 'running') FROM planning_operations WHERE operation_id = ?`
	}
	var active bool
	err := o.db.QueryRowContext(ctx, query, owner.ID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return active, err
}

// sweepBrowsers closes, in the background, the tabs of attempts and planner
// turns that ended and the browsers nothing is left in. One sweep runs at a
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
