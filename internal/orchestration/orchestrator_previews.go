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

	"kingdom/internal/preview"
	"kingdom/internal/processguardian"
)

const (
	// previewIdleTimeout is how long a preview runs with no viewer.
	previewIdleTimeout = 10 * time.Minute
	previewCancelGrace = 5 * time.Second
	previewCancelForce = 5 * time.Second
)

// newPreviewManager keeps previews' guardians and logs under the runtime
// folder, out of the sandbox's reach, and each server's home and scratch in
// the user's cache folder, like runs' homes, in a folder of this project's
// own so one project's recovery never touches another's.
func newPreviewManager(db *sql.DB, runtimeRoot string, sandboxes preview.Sandboxes, uiOrigin string, o *orchestrationLoop) (*preview.Manager, error) {
	root, err := filepath.Abs(filepath.Join(runtimeRoot, "previews"))
	if err != nil {
		return nil, err
	}
	guardians := filepath.Join(root, "guardians")
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: guardians, CancelGrace: previewCancelGrace, CancelForce: previewCancelForce})
	if err != nil {
		return nil, fmt.Errorf("initialize the preview guardian: %w", err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("find the user cache folder for previews: %w", err)
	}
	project := sha256.Sum256([]byte(root))
	return preview.NewManager(preview.Config{
		DB: db, Runner: runner, Sandboxes: sandboxes, Runs: previewRuns{o},
		StateRoot:           filepath.Join(cache, "kingdom", "previews", hex.EncodeToString(project[:8])),
		LogRoot:             filepath.Join(root, "logs"),
		GuardianRuntimeRoot: guardians,
		IdleTimeout:         previewIdleTimeout,
		UIOrigin:            uiOrigin,
		Now:                 time.Now,
		NewID:               newPreviewID,
	})
}

func newPreviewID() string {
	return "preview_" + rand.Text()
}

// previewRuns tells the preview manager where a run's folder is and whether
// the run ended.
type previewRuns struct{ o *orchestrationLoop }

// Folder is the folder the run's agents work in: the run's own folder, or
// its Git worktree. A run that never got one, or whose folder was removed,
// has no preview.
func (r previewRuns) Folder(ctx context.Context, runID string) (string, error) {
	record, err := r.o.fsStore.GetExecutionTarget(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", preview.ErrNoFolder
	}
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(record.ExecutionRoot); err != nil || !info.IsDir() {
		return "", preview.ErrNoFolder
	}
	return record.ExecutionRoot, nil
}

func (r previewRuns) Ended(ctx context.Context, runID string) (bool, error) {
	return r.o.runEnded(ctx, runID)
}

// stopEndedRunPreviews stops, in the background, the previews of runs that
// ended. One sweep runs at a time and none outlives the dispatch loop.
func (o *orchestrationLoop) stopEndedRunPreviews(ctx context.Context) {
	if o.previews == nil || !o.previewSweep.CompareAndSwap(false, true) {
		return
	}
	o.previewSweepWork.Add(1)
	go func() {
		defer o.previewSweepWork.Done()
		defer o.previewSweep.Store(false)
		if err := o.previews.StopEndedRuns(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("stopping the previews of ended runs deferred", "error", err)
		}
	}()
}

// recoverPreviews closes the records of previews proven stopped since an
// earlier process started them.
func (o *orchestrationLoop) recoverPreviews(ctx context.Context) error {
	if o.previews == nil {
		return nil
	}
	unproven, err := o.previews.Recover(ctx)
	if unproven > 0 {
		slog.Warn("previews from an earlier process are not yet proven stopped", "count", unproven)
	}
	return err
}
