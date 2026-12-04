//go:build darwin || linux

package orchestration

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/runtimefs"
	"kingdom/internal/testutil/testdb"
	"kingdom/internal/workspace"
)

func TestAgentFolderKeepsTheProjectsLinks(t *testing.T) {
	files := map[string]string{
		"AGENTS.md":   "rules",
		"CLAUDE.md":   linkTo("AGENTS.md"),
		"shared/a.js": "a",
		"app/lib":     linkTo("../shared"),
		"broken":      linkTo("missing"),
		"outside":     linkTo("/etc/hosts"),
	}
	for _, mode := range []string{PublishModeDirect, PublishModeGitWorktree} {
		t.Run(mode, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "project")
			writeFixtureFiles(t, project, files)
			if mode == PublishModeGitWorktree {
				commitFixtureProject(t, project)
			}
			db := testdb.Open(t)
			seedMinimumGraph(t, db)
			store, err := runtimefs.NewStore(db, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			loop := orchestrationLoop{db: db, fsStore: store, executionStore: executionstore.New(db), yoloRoot: project, runWorktrees: workspace.NewRunWorktreeStore(db), now: time.Now}
			ctx := context.Background()
			prepared, err := loop.resolveExecutionWorkspaceContextForMode(ctx, "run_1", mode)
			if err != nil {
				t.Fatal(err)
			}
			if err := loop.prepareExecutionWorkspaceContext(ctx, prepared.ExecutionRoot, prepared); err != nil {
				t.Fatal(err)
			}
			if got := readTrackedFiles(t, prepared.ExecutionRoot); !maps.Equal(got, files) {
				t.Fatalf("agent's folder = %v, want %v", got, files)
			}
			if mode == PublishModeGitWorktree {
				if status := privateGitCommand(t, prepared.ExecutionRoot, "status", "--short"); status != "" {
					t.Fatalf("the worktree is not clean before the agent starts:\n%s", status)
				}
			}
		})
	}
}

func TestBuilderLinkChangesReachTheProject(t *testing.T) {
	before := map[string]string{
		"real/a.txt":    "a",
		"kept":          linkTo("real"),
		"changed":       linkTo("real"),
		"deleted":       linkTo("real"),
		"file-to-link":  "real",
		"link-to-file":  linkTo("real"),
		"to-link/a.txt": "a",
		"to-folder":     linkTo("real"),
	}
	after := map[string]string{
		"real/a.txt":   "a",
		"kept":         linkTo("real"),
		"changed":      linkTo("real/a.txt"),
		"new/link":     linkTo("../real"),
		"broken":       linkTo("missing"),
		"outside":      linkTo("/etc/hosts"),
		"file-to-link": linkTo("real"),
		// Only the kind changes here, not the stored text.
		"link-to-file":     "real",
		"to-link":          linkTo("real"),
		"to-folder/b.txt":  "b",
		"to-folder/b.link": linkTo("b.txt"),
	}
	for _, mode := range []string{PublishModeDirect, PublishModeGitWorktree} {
		t.Run(mode, func(t *testing.T) {
			f := newBuilderPublicationFixture(t, mode, before, after)
			if mode == PublishModeDirect {
				// The link is on disk, but its result is not recorded yet.
				mustExec(t, f.loop.db, `CREATE TRIGGER interrupt_link BEFORE INSERT ON run_publication_entries WHEN NEW.path = 'file-to-link' BEGIN SELECT RAISE(ABORT,'interrupted'); END`)
				if err := f.publish(true); err == nil {
					t.Fatal("the interruption was hidden")
				}
				mustExec(t, f.loop.db, `DROP TRIGGER interrupt_link`)
			}
			for range 2 {
				if err := f.publish(true); err != nil {
					t.Fatal(err)
				}
				if got := readTrackedFiles(t, f.publishedRoot(t)); !maps.Equal(got, after) {
					t.Fatalf("published files = %v, want %v", got, after)
				}
			}
			if conflicts := countTestRows(t, f.loop.db, `SELECT COUNT(1) FROM run_publication_entries WHERE status <> 'published'`); conflicts != 0 {
				t.Fatalf("%d changes were not published", conflicts)
			}
		})
	}
}

func TestLinkChangedOutsideKingdomIsAConflict(t *testing.T) {
	before := map[string]string{"changed": linkTo("a"), "deleted": linkTo("a"), "now-a-file": linkTo("a"), "other.txt": "old"}
	after := map[string]string{"changed": linkTo("b"), "now-a-file": linkTo("b"), "other.txt": "new"}
	f := newBuilderPublicationFixture(t, PublishModeDirect, before, after)
	operator := map[string]string{"changed": linkTo("mine"), "deleted": linkTo("mine"), "now-a-file": "a"}
	writeFixtureFiles(t, f.project, operator)
	want := maps.Clone(operator)
	want["other.txt"] = "new"
	for range 2 {
		if err := f.publish(true); err != nil {
			t.Fatal(err)
		}
		if got := readTrackedFiles(t, f.project); !maps.Equal(got, want) {
			t.Fatalf("project files = %v, want %v", got, want)
		}
		if conflicts := countTestRows(t, f.loop.db, `SELECT COUNT(1) FROM run_publication_entries WHERE status = 'conflicted'`); conflicts != 3 {
			t.Fatalf("%d conflicts, want 3", conflicts)
		}
	}
}

// Reviewers have no shell, and their file tools cannot show a link as one.
func TestReviewersAreToldWhereLinksPoint(t *testing.T) {
	f := newBuilderPublicationFixture(t, PublishModeDirect, map[string]string{"file.txt": "a"}, map[string]string{"file.txt": linkTo("../shared/file.txt")})
	mustExec(t, f.loop.db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_builder', 'wfdef_1', 'implementation', 'builder', 'delegated_execution', '2026-03-01T12:00:00Z')`)
	if err := f.publish(true); err != nil {
		t.Fatal(err)
	}
	manifest := f.loop.builderEvidenceManifestForRun(context.Background(), "run_1")
	if !strings.Contains(manifest, "  - file.txt (symbolic link to \"../shared/file.txt\")\n") || !strings.Contains(manifest, "File search leaves out symbolic links") {
		t.Fatalf("reviewers are not told about the link:\n%s", manifest)
	}
}
