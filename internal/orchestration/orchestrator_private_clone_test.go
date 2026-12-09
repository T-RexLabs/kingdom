package orchestration

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/runtimefs"
	"kingdom/internal/testutil/testdb"
	"kingdom/internal/workspace"
)

func TestRunFolderIsLentOnlyWhileItHoldsThePinnedSnapshot(t *testing.T) {
	ctx := context.Background()
	db := testdb.Open(t)
	seedMinimumGraph(t, db)
	store, err := runtimefs.NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	loop := orchestrationLoop{db: db, fsStore: store, now: time.Now}
	lent := func() bool {
		t.Helper()
		var folder string
		ok, err := loop.withRunFolderAt(ctx, "run_1", "saved", func(target runtimefs.RunExecutionTarget) (bool, error) {
			folder = target.ExecutionRoot
			// Other copies may read the run's folder at the same time.
			if shared, err := loop.withRunFolderAt(ctx, "run_1", "saved", func(runtimefs.RunExecutionTarget) (bool, error) { return true, nil }); err != nil || !shared {
				t.Fatalf("a second copy could not share the run folder: %v, %v", shared, err)
			}
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if ok && folder != store.RunTargetRoot("run_1") {
			t.Fatalf("lent folder %q", folder)
		}
		return ok
	}
	if lent() {
		t.Fatal("lent a run folder without an execution target")
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := store.EnsureExecutionTarget(ctx, runtimefs.EnsureExecutionTargetRequest{RunID: "run_1", TargetMode: PublishModeDirect, SourceRoot: t.TempDir(), ExecutionRoot: store.RunTargetRoot("run_1"), PublishRoot: t.TempDir(), SourceSnapshotID: "source", TrustedSnapshotID: "saved", PublishedSnapshotID: "source", State: "trusted", CreatedAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if !lent() {
		t.Fatal("did not lend a trusted run folder at the pinned snapshot")
	}
	unlock := loop.lockRunWorkspace("run_1")
	if lent() {
		t.Fatal("lent the run folder while its workspace was held")
	}
	unlock()
	if err := store.UpdateExecutionTargetState(ctx, "run_1", "attempt_dirty", "saved", "", at); err != nil {
		t.Fatal(err)
	}
	if lent() {
		t.Fatal("lent the run folder while a builder owns it")
	}
	if err := store.UpdateExecutionTargetState(ctx, "run_1", "trusted", "later", "", at); err != nil {
		t.Fatal(err)
	}
	if lent() {
		t.Fatal("lent the run folder at another snapshot")
	}
}

// A cloned private checkout must be the one checking out the seed and
// restoring the snapshot makes: the same files, index view and HEAD.
func TestPrivateGitWorkspaceCloneMatchesTheCheckout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	for _, projectRel := range []string{".", "apps/service"} {
		t.Run(projectRel, func(t *testing.T) {
			ctx := context.Background()
			parent := t.TempDir()
			source := filepath.Join(parent, "source")
			project := filepath.Join(source, filepath.FromSlash(projectRel))
			privateGitWrite(t, filepath.Join(project, "README.md"), "seed\n")
			privateGitWrite(t, filepath.Join(project, "kingdom-artifacts", "report.md"), "committed under a protected path\n")
			privateGitWrite(t, filepath.Join(source, "outside.txt"), "outside the project\n")
			privateGitWrite(t, filepath.Join(project, "removed.txt"), "deleted by the builder\n")
			privateGitWrite(t, filepath.Join(project, "same.txt"), "aaaa\n")
			privateGitCommand(t, source, "init", "--quiet")
			privateGitCommand(t, source, "add", ".")
			privateGitCommand(t, source, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--quiet", "-m", "Seed")
			seed := privateGitCommand(t, source, "rev-parse", "HEAD")

			db := testdb.Open(t)
			seedMinimumGraph(t, db)
			for _, attempt := range []string{"1", "2", "3", "4"} {
				mustExec(t, db, `INSERT INTO attempt_executions (attempt_id,run_id,node_run_id,state,execution_mode,completion_mode,created_at,updated_at) VALUES ('run_1:inspection:`+attempt+`','run_1','nr_1','queued','provider_backed','server_response','2026-09-30T12:00:00Z','2026-09-30T12:00:00Z')`)
			}
			store, err := runtimefs.NewStore(db, filepath.Join(parent, "runtime"))
			if err != nil {
				t.Fatal(err)
			}
			loop := orchestrationLoop{db: db, fsStore: store, executionStore: executionstore.New(db), runWorktrees: workspace.NewRunWorktreeStore(db), yoloRoot: project, now: time.Now}
			builder, err := loop.ensureRunWorktree(ctx, project, "run_1")
			if err != nil {
				t.Fatal(err)
			}
			// The run worktree's index as it looks minutes later: its entries are
			// older than the index itself, so Git trusts them without reading.
			hourAgo := time.Now().Add(-time.Hour)
			if err := os.Chtimes(filepath.Join(builder.ProjectRoot, "same.txt"), hourAgo, hourAgo); err != nil {
				t.Fatal(err)
			}
			privateGitCommand(t, builder.ProjectRoot, "update-index", "--refresh")
			// As when the run's target is made: the seed, as the run worktree holds it.
			if _, err := store.CaptureSnapshot(ctx, runtimefs.CaptureSnapshotRequest{SnapshotID: "seed", RunID: "run_1", SnapshotKind: "baseline", RootPath: builder.ProjectRoot, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
				t.Fatal(err)
			}
			privateGitWrite(t, filepath.Join(builder.ProjectRoot, "README.md"), "reviewed implementation\n")
			privateGitWrite(t, filepath.Join(builder.ProjectRoot, "deliverable.txt"), "new deliverable\n")
			privateGitWrite(t, filepath.Join(builder.ProjectRoot, "node_modules", "pkg", "index.js"), "builder dependency\n")
			if err := os.Remove(filepath.Join(builder.ProjectRoot, "removed.txt")); err != nil {
				t.Fatal(err)
			}
			// Same size, modification time put back: only the change time moves.
			same := filepath.Join(builder.ProjectRoot, "same.txt")
			info, err := os.Stat(same)
			if err != nil {
				t.Fatal(err)
			}
			privateGitWrite(t, same, "bbbb\n")
			if err := os.Chtimes(same, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(30 * time.Millisecond) // So the capture records every file.
			at := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := store.CaptureSnapshot(ctx, runtimefs.CaptureSnapshotRequest{SnapshotID: "review-input", RunID: "run_1", SnapshotKind: "attempt_result", RootPath: builder.ProjectRoot, CreatedAt: at, Record: store.RunFolderRecord("run_1")}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.EnsureExecutionTarget(ctx, runtimefs.EnsureExecutionTargetRequest{RunID: "run_1", TargetMode: PublishModeGitWorktree, SourceRoot: project, ExecutionRoot: builder.ProjectRoot, PublishRoot: builder.ProjectRoot, SourceSnapshotID: "seed", TrustedSnapshotID: "review-input", PublishedSnapshotID: "seed", State: "trusted", CreatedAt: at, UpdatedAt: at}); err != nil {
				t.Fatal(err)
			}
			prepare := func(attempt string) (string, bool) {
				t.Helper()
				private, _, err := loop.preparePrivateGitWorkspace(ctx, "run_1", "run_1:inspection:"+attempt, "review-input")
				if err != nil {
					t.Fatal(err)
				}
				checkout := filepath.Join(store.ResponseOnlyWorkspaceRoot("run_1", "run_1:inspection:"+attempt), "repository")
				cloned := exec.Command("git", "-C", checkout, "config", "core.checkStat").Run() == nil
				if changes, err := store.CountChangesAgainstSnapshot(ctx, private, "review-input", runtimefs.FileRecord{}); err != nil || changes != 0 {
					t.Fatalf("private copy differs from the snapshot in %d entries: %v", changes, err)
				}
				return checkout, cloned
			}

			clone, cloned := prepare("1")
			if want := runtime.GOOS == "darwin"; cloned != want {
				t.Fatalf("cloned = %v, want %v on %s", cloned, want, runtime.GOOS)
			}
			if err := store.UpdateExecutionTargetState(ctx, "run_1", "attempt_dirty", "review-input", "", at); err != nil {
				t.Fatal(err)
			}
			checkedOut, cloned := prepare("2")
			if cloned {
				t.Fatal("cloned the run folder while a builder owns it")
			}
			for _, view := range []func(root string) string{
				func(root string) string {
					return privateGitCommand(t, root, "status", "--porcelain=v1", "--untracked-files=all")
				},
				func(root string) string {
					return privateGitCommand(t, root, "rev-parse", "HEAD") + " " + privateGitCommand(t, root, "status", "--branch", "--porcelain=v2", "--untracked-files=no")
				},
				func(root string) string { return privateTreeListing(t, root) },
			} {
				if got, want := view(clone), view(checkedOut); got != want {
					t.Fatalf("cloned checkout differs:\n%s\nwant:\n%s", got, want)
				}
			}
			if got := privateGitCommand(t, clone, "rev-parse", "HEAD"); got != seed {
				t.Fatalf("cloned HEAD = %s, want the seed %s", got, seed)
			}

			// A change an agent staged in the run worktree is not the seed's index.
			if err := store.UpdateExecutionTargetState(ctx, "run_1", "trusted", "review-input", "", at); err != nil {
				t.Fatal(err)
			}
			privateGitCommand(t, builder.ProjectRoot, "add", "README.md")
			if _, cloned := prepare("3"); cloned {
				t.Fatal("cloned with the run worktree's staged index")
			}
			// An entry Git skips would hide its file from the reviewer's view.
			privateGitCommand(t, builder.ProjectRoot, "reset", "--quiet", "--", "README.md")
			privateGitCommand(t, builder.ProjectRoot, "update-index", "--skip-worktree", "--", "same.txt")
			if _, cloned := prepare("4"); cloned {
				t.Fatal("cloned with an index that skips entries")
			}
		})
	}
}

// privateTreeListing lists every file and link below root except Git's own
// metadata, with its content.
func privateTreeListing(t *testing.T, root string) string {
	t.Helper()
	listing := ""
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == ".git" {
			return filepath.SkipDir
		}
		if entry.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		listing += rel + ": " + string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return listing
}
