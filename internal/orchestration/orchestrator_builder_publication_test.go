package orchestration

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
	"kingdom/internal/workspace"
)

// Names such as "report", "check", and "verification" are ordinary project
// file names. They must not decide where the builder's work ends up.
func TestBuilderChangesReachTheProjectWhateverTheirNames(t *testing.T) {
	before := map[string]string{
		"README.md":                 "unchanged",
		"services/shop/checkout.js": "old checkout",
		"docs/verification.md":      "old verification",
		"tools/check-old.js":        "obsolete check",
		"reports/last-year.txt":     "obsolete report",
	}
	after := map[string]string{
		"README.md":                  "unchanged",
		"services/shop/checkout.js":  "new checkout",
		"docs/verification.md":       "new verification",
		"reports/inventory.txt":      "new report",
		"tools/late-fee-report.mjs":  "new report tool",
		"tests/verification_test.go": "new verification test",
	}
	for _, mode := range []string{PublishModeDirect, PublishModeGitWorktree} {
		t.Run(mode, func(t *testing.T) {
			f := newBuilderPublicationFixture(t, mode, before, after)
			mustExec(t, f.loop.db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_builder', 'wfdef_1', 'implementation', 'builder', 'delegated_execution', '2026-03-01T12:00:00Z')`)

			for range 2 {
				if err := f.publish(true); err != nil {
					t.Fatal(err)
				}
				published := f.publishedRoot(t)
				if mode == PublishModeGitWorktree {
					if got := readTrackedFiles(t, f.project); !maps.Equal(got, before) {
						t.Errorf("the project changed although the run has its own worktree: %v", got)
					}
				}
				if got := readTrackedFiles(t, published); !maps.Equal(got, after) {
					t.Errorf("published files = %v, want %v", got, after)
				}
				if err := filepath.WalkDir(filepath.Join(published, "kingdom-artifacts"), func(path string, entry fs.DirEntry, err error) error {
					if err == nil && !entry.IsDir() {
						t.Errorf("builder file was set aside as %s", path)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}

			manifest := f.loop.builderEvidenceManifestForRun(context.Background(), "run_1")
			for path, body := range after {
				if body != before[path] && !strings.Contains(manifest+"\n", "  - "+path+"\n") {
					t.Errorf("reviewers are not told about %s:\n%s", path, manifest)
				}
			}
			for path := range before {
				if _, kept := after[path]; !kept && !strings.Contains(manifest+"\n", "  - "+path+" (deleted)\n") {
					t.Errorf("reviewers are not told that %s is gone:\n%s", path, manifest)
				}
			}
		})
	}
}

// Deleting a folder's files leaves the empty folder behind, where the builder
// may have put a file of the same name.
func TestBuilderReplacesFolderWithFile(t *testing.T) {
	before := map[string]string{"README.md": "unchanged", "notes/a.txt": "a", "notes/deep/b.txt": "b"}
	after := map[string]string{"README.md": "unchanged", "notes": "one file now"}
	for _, mode := range []string{PublishModeDirect, PublishModeGitWorktree} {
		t.Run(mode, func(t *testing.T) {
			f := newBuilderPublicationFixture(t, mode, before, after)
			for range 2 {
				if err := f.publish(true); err != nil {
					t.Fatal(err)
				}
				if got := readTrackedFiles(t, f.publishedRoot(t)); !maps.Equal(got, after) {
					t.Fatalf("published files = %v, want %v", got, after)
				}
			}
		})
	}
}

func TestFolderWithOtherFilesIsAConflict(t *testing.T) {
	f := newBuilderPublicationFixture(t, PublishModeDirect, map[string]string{"notes/a.txt": "a"}, map[string]string{"notes": "one file now"})
	writeFixtureFiles(t, f.project, map[string]string{"notes/mine.txt": "operator"})
	if err := os.Mkdir(filepath.Join(f.project, "notes", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.publish(true); err != nil {
			t.Fatal(err)
		}
		if got := readTrackedFiles(t, f.project); !maps.Equal(got, map[string]string{"notes/mine.txt": "operator"}) {
			t.Fatalf("project files = %v", got)
		}
		if _, err := os.Stat(filepath.Join(f.project, "notes", "empty")); err != nil {
			t.Fatalf("a conflict changed the folder: %v", err)
		}
		var status, reason string
		if err := f.loop.db.QueryRow(`SELECT status,reason_code FROM run_publication_entries WHERE path='notes'`).Scan(&status, &reason); err != nil || status != "conflicted" || reason != "changed_outside_kingdom" {
			t.Fatalf("publication entry: status=%q reason=%q err=%v", status, reason, err)
		}
	}
}

// The builder creates a file in a folder that meanwhile became a link in the
// project.
func TestLinkInsteadOfParentFolderIsAConflict(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project")
	writeFixtureFiles(t, project, map[string]string{"real/a.txt": "a"})
	f := newBuilderResultFixture(t, project, func(workspace string) {
		writeFixtureFiles(t, workspace, map[string]string{"notes/new.txt": "new", "other.txt": "other"})
	})
	writeFixtureFiles(t, project, map[string]string{"notes": linkTo("real")})
	for range 2 {
		if err := f.publish(true); err != nil {
			t.Fatal(err)
		}
		if got, want := readTrackedFiles(t, project), map[string]string{"real/a.txt": "a", "notes": linkTo("real"), "other.txt": "other"}; !maps.Equal(got, want) {
			t.Fatalf("project files = %v, want %v", got, want)
		}
		var status string
		if err := f.loop.db.QueryRow(`SELECT status FROM run_publication_entries WHERE path='notes/new.txt'`).Scan(&status); err != nil || status != "conflicted" {
			t.Fatalf("publication entry: status=%q err=%v", status, err)
		}
	}
}

func TestArtifactKindFollowsTheStep(t *testing.T) {
	for _, test := range []struct {
		node nodeDefinition
		want string
	}{
		{nodeDefinition{NodeID: "implementation", NodeClass: workflow.NodeClassDelegatedExecution}, "deliverable"},
		{nodeDefinition{NodeID: "completion", NodeClass: workflow.NodeClassDelegatedExecution}, "deliverable"},
		{nodeDefinition{NodeID: "quality_validation", NodeClass: workflow.NodeClassValidationGates}, "verification"},
		{nodeDefinition{NodeID: "execution_review", NodeClass: workflow.NodeClassExecutionReview}, "orchestration_meta"},
		{nodeDefinition{NodeID: "completion", NodeClass: workflow.NodeClassCompletion}, "orchestration_meta"},
	} {
		if got := artifactKindForNode(test.node); got != test.want {
			t.Errorf("%s step %q: kind = %q, want %q", test.node.NodeClass, test.node.NodeID, got, test.want)
		}
	}
}

// newBuilderPublicationFixture has a project with the files in before, and a
// successful builder attempt that left the files in after.
func newBuilderPublicationFixture(t *testing.T, mode string, before, after map[string]string) artifactShapeFixture {
	t.Helper()
	// Managed worktrees live next to the project.
	project := filepath.Join(t.TempDir(), "project")
	writeFixtureFiles(t, project, before)
	if mode == PublishModeGitWorktree {
		commitFixtureProject(t, project)
	}
	f := newBuilderResultFixture(t, project, func(workspace string) {
		for path := range before {
			if _, kept := after[path]; !kept {
				if err := os.RemoveAll(filepath.Join(workspace, strings.Split(path, "/")[0])); err != nil {
					t.Fatal(err)
				}
			}
		}
		writeFixtureFiles(t, workspace, after)
	})
	f.publishMode = mode
	f.loop.runWorktrees = workspace.NewRunWorktreeStore(f.loop.db)
	return f
}

func commitFixtureProject(t *testing.T, project string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required for worktree publication")
	}
	privateGitCommand(t, project, "init", "--quiet")
	privateGitCommand(t, project, "add", ".")
	privateGitCommand(t, project, "-c", "user.name=Kingdom Test", "-c", "user.email=kingdom-test@example.invalid", "commit", "--quiet", "-m", "seed")
}

func (f artifactShapeFixture) publishedRoot(t *testing.T) string {
	t.Helper()
	if f.publishMode != PublishModeGitWorktree {
		return f.project
	}
	record, err := f.loop.runWorktrees.GetByRun(context.Background(), "run_1")
	if err != nil {
		t.Fatal(err)
	}
	return record.WorktreePath
}

func readTrackedFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	pinned, err := securefs.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := trackedfs.VisitTrackedEntriesRoot(context.Background(), pinned, func(entry trackedfs.TrackedEntry) error {
		path := filepath.Join(root, filepath.FromSlash(entry.RelativePath))
		if entry.Type == securefs.EntryTypeSymlink {
			target, err := os.Readlink(path)
			files[entry.RelativePath] = linkTo(target)
			return err
		}
		body, err := os.ReadFile(path)
		files[entry.RelativePath] = string(body)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}
