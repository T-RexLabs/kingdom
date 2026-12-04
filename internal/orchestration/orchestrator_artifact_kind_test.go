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
			// Managed worktrees live next to the project.
			project := filepath.Join(t.TempDir(), "project")
			writeFixtureFiles(t, project, before)
			if mode == PublishModeGitWorktree {
				if _, err := exec.LookPath("git"); err != nil {
					t.Skip("Git is required for worktree publication")
				}
				privateGitCommand(t, project, "init", "--quiet")
				privateGitCommand(t, project, "add", ".")
				privateGitCommand(t, project, "-c", "user.name=Kingdom Test", "-c", "user.email=kingdom-test@example.invalid", "commit", "--quiet", "-m", "seed")
			}
			f := newBuilderResultFixture(t, project, func(workspace string) {
				for path := range before {
					if _, kept := after[path]; !kept {
						if err := os.Remove(filepath.Join(workspace, filepath.FromSlash(path))); err != nil {
							t.Fatal(err)
						}
					}
				}
				writeFixtureFiles(t, workspace, after)
			})
			f.publishMode = mode
			f.loop.runWorktrees = workspace.NewRunWorktreeStore(f.loop.db)
			mustExec(t, f.loop.db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_builder', 'wfdef_1', 'implementation', 'builder', 'delegated_execution', '2026-03-01T12:00:00Z')`)

			for range 2 {
				if err := f.publish(true); err != nil {
					t.Fatal(err)
				}
				published := project
				if mode == PublishModeGitWorktree {
					record, err := f.loop.runWorktrees.GetByRun(context.Background(), "run_1")
					if err != nil {
						t.Fatal(err)
					}
					published = record.WorktreePath
					if got := readTrackedFiles(t, project); !maps.Equal(got, before) {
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
				if body != before[path] && !strings.Contains(manifest, "  - "+path+"\n") && !strings.HasSuffix(manifest, "  - "+path) {
					t.Errorf("reviewers are not told about %s:\n%s", path, manifest)
				}
			}
		})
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

func readTrackedFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := trackedfs.VisitTrackedFiles(context.Background(), root, func(file trackedfs.TrackedFile) error {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file.RelativePath)))
		files[file.RelativePath] = string(body)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}
