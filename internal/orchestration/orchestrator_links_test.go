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

// A folder that holds only links must not be taken for a file that was deleted,
// and a deleted path can come back as a link in the next attempt.
func TestLinkPublicationAcrossAttempts(t *testing.T) {
	f := newBuilderPublicationFixture(t, PublishModeGitWorktree, map[string]string{"was-a-file": "a"}, map[string]string{"was-a-file/link": linkTo("../x")})
	for range 2 {
		if err := f.publish(true); err != nil {
			t.Fatal(err)
		}
	}

	f = newBuilderPublicationFixture(t, PublishModeDirect, map[string]string{"logo.png": "a"}, map[string]string{"other": "b"})
	if err := f.publish(true); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	writeFixtureFiles(t, f.workspace, map[string]string{"logo.png": linkTo("other")})
	if _, err := f.loop.fsStore.CaptureSnapshot(ctx, runtimefs.CaptureSnapshotRequest{SnapshotID: "next", ParentSnapshotID: "shape-result", RunID: "run_1", SnapshotKind: "attempt_result", RootPath: f.workspace, CreatedAt: "2026-09-30T01:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.loop.db, `INSERT INTO node_runs (node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id,row_version) SELECT 'nr_next',run_id,node_id,2,wave,node_status,required_role,agent_id,1 FROM node_runs WHERE node_run_id='nr_builder_1'`)
	mustExec(t, f.loop.db, `INSERT INTO attempt_executions (attempt_id,run_id,node_run_id,state,completion_mode,base_snapshot_id,result_snapshot_id,created_at,updated_at) VALUES ('next-attempt','run_1','nr_next','committed_success','server_response','shape-result','next','2026-09-30T01:00:00Z','2026-09-30T01:00:00Z')`)
	if err := f.loop.persistExecutionArtifact(ctx, runSnapshot{RunID: "run_1", PublishMode: PublishModeDirect}, f.node, nodeAttempt{NodeID: f.node.NodeID, NodeRunID: "nr_next", Attempt: 2}, "next-attempt", f.workspace, "2026-09-30T01:00:00Z", "completed", true); err != nil {
		t.Fatal(err)
	}
	if got, want := readTrackedFiles(t, f.project), map[string]string{"logo.png": linkTo("other"), "other": "b"}; !maps.Equal(got, want) {
		t.Fatalf("project files = %v, want %v", got, want)
	}
	var mime string
	if err := f.loop.db.QueryRow(`SELECT mime FROM artifacts WHERE attempt_id='next-attempt'`).Scan(&mime); err != nil || mime != "text/plain" {
		t.Fatalf("a link's content has type %q, err=%v", mime, err)
	}
}

// Such a link is left out, which must not look like a deleted file.
func TestInstructionsReplacedByALinkToTheOutsideAreKept(t *testing.T) {
	before := map[string]string{"AGENTS.md": "rules", "app/AGENTS.md": linkTo("../AGENTS.md"), "main.txt": "old"}
	after := map[string]string{"AGENTS.md": linkTo("/etc/hosts"), "app/AGENTS.md": linkTo("/etc/hosts"), "main.txt": "new"}
	for _, mode := range []string{PublishModeDirect, PublishModeGitWorktree} {
		t.Run(mode, func(t *testing.T) {
			f := newBuilderPublicationFixture(t, mode, before, after)
			if err := f.publish(true); err != nil {
				t.Fatal(err)
			}
			want := maps.Clone(before)
			want["main.txt"] = "new"
			if got := readTrackedFiles(t, f.publishedRoot(t)); !maps.Equal(got, want) {
				t.Fatalf("published files = %v, want %v", got, want)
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
	// What a failed attempt left behind is not in the files under review.
	mustExec(t, f.loop.db, `INSERT INTO attempt_executions (attempt_id,run_id,node_run_id,state,completion_mode,created_at,updated_at) VALUES ('failed','run_1','nr_1','committed_failure','server_response','2026-09-30T00:30:00Z','2026-09-30T00:30:00Z')`)
	mustExec(t, f.loop.db, `INSERT INTO artifacts (artifact_id,run_id,node_run_id,attempt_id,artifact_kind,name,mime,path,sha256,size_bytes,mode_bits,producer_role,created_at) VALUES ('failed_artifact','run_1','nr_1','failed','deliverable','failed.txt','text/plain','failed.txt','x',1,420,'builder','2026-09-30T00:30:00Z')`)
	for _, attempt := range []string{"first", "rework without changes"} {
		if attempt != "first" {
			mustExec(t, f.loop.db, `INSERT INTO node_runs (node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id,row_version) SELECT 'nr_rework',run_id,node_id,2,wave,node_status,required_role,agent_id,1 FROM node_runs WHERE node_run_id='nr_builder_1'`)
			mustExec(t, f.loop.db, `INSERT INTO attempt_executions (attempt_id,run_id,node_run_id,state,completion_mode,created_at,updated_at) VALUES ('rework','run_1','nr_rework','committed_success','server_response','2026-09-30T01:00:00Z','2026-09-30T01:00:00Z')`)
		}
		manifest := f.loop.builderEvidenceManifestForRun(context.Background(), "run_1")
		if !strings.Contains(manifest, "  - file.txt (symbolic link to \"../shared/file.txt\")\n") || !strings.Contains(manifest, "check links here") {
			t.Fatalf("%s: reviewers are not told about the link:\n%s", attempt, manifest)
		}
		if strings.Contains(manifest, "failed.txt") {
			t.Fatalf("%s: reviewers are told about a failed attempt:\n%s", attempt, manifest)
		}
	}
}
