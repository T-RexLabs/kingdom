//go:build darwin || linux

package runtimefs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/testutil/testdb"
	"kingdom/internal/trackedfs"
)

func writeTestLink(t *testing.T, root, path, target string) {
	t.Helper()
	link := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func assertTestLinks(t *testing.T, root string, links map[string]string) {
	t.Helper()
	for path, want := range links {
		if got, err := os.Readlink(filepath.Join(root, filepath.FromSlash(path))); err != nil || got != want {
			t.Fatalf("%s links to %q err=%v, want %q", path, got, err, want)
		}
	}
}

func TestSnapshotKeepsLinksWithoutFollowingThem(t *testing.T) {
	db := testdb.Open(t)
	seedRuntimeFSRun(t, db, "run_links")
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source, outside := t.TempDir(), t.TempDir()
	writeTestFile(t, source, "real/file.txt", "inside")
	writeTestFile(t, outside, "guard.txt", "outside")
	links := map[string]string{
		"relative":        "real/file.txt",
		"nested/folder":   "../real",
		"broken":          "missing",
		"absolute/file":   filepath.Join(outside, "guard.txt"),
		"absolute/folder": outside,
		"above":           "../../..",
	}
	for path, target := range links {
		writeTestLink(t, source, path, target)
	}
	// They stand for folders that are not project content either.
	writeTestLink(t, source, "node_modules", outside)
	writeTestLink(t, source, "app/.venv", outside)
	base, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "links", RunID: "run_links", SnapshotKind: "baseline", RootPath: source, CreatedAt: "2026-03-01T12:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "links_again", ParentSnapshotID: base.SnapshotID, RunID: "run_links", SnapshotKind: "attempt_result", RootPath: source, CreatedAt: "2026-03-01T12:00:01Z"})
	if err != nil {
		t.Fatal(err)
	}
	var changes int
	if err := db.QueryRow(`SELECT COUNT(*) FROM filesystem_snapshot_entries WHERE snapshot_id='links_again'`).Scan(&changes); err != nil || changes != 0 {
		t.Fatalf("unchanged links were saved as %d changes, err=%v", changes, err)
	}

	fresh, leftovers, private := t.TempDir(), t.TempDir(), t.TempDir()
	writeTestFile(t, leftovers, "relative", "a file in the link's place")
	writeTestFile(t, leftovers, "nested/folder/node_modules/x.js", "a folder in the link's place")
	writeTestLink(t, leftovers, "broken", filepath.Join(outside, "guard.txt"))
	writeTestLink(t, leftovers, "absolute", outside)
	writeTestLink(t, leftovers, "real", outside)
	writeTestLink(t, leftovers, "extra", outside)
	writeTestLink(t, leftovers, "node_modules", outside)
	for _, root := range []string{fresh, leftovers} {
		for range 2 {
			if err := store.RestoreSnapshot(ctx, again.SnapshotID, root, FileRecord{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := store.MaterializeSnapshot(ctx, again.SnapshotID, private); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{fresh, leftovers, private} {
		assertTestLinks(t, root, links)
		assertTestFile(t, root, "real/file.txt", "inside")
		for _, path := range []string{"extra", "node_modules", "app/.venv"} {
			if _, err := os.Lstat(filepath.Join(root, path)); !os.IsNotExist(err) {
				t.Fatalf("%s was saved or left: %v", path, err)
			}
		}
		if changes, err := store.CountChangesAgainstSnapshot(ctx, root, again.SnapshotID, FileRecord{}); err != nil || changes != 0 {
			t.Fatalf("restored workspace has %d changes, err=%v", changes, err)
		}
	}
	if err := os.Remove(filepath.Join(fresh, "broken")); err != nil {
		t.Fatal(err)
	}
	if changes, err := store.CountChangesAgainstSnapshot(ctx, fresh, again.SnapshotID, FileRecord{}); err != nil || changes != 1 {
		t.Fatalf("a deleted link counts as %d changes, err=%v", changes, err)
	}
	assertTestFile(t, outside, "guard.txt", "outside")
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
		t.Fatalf("a link target changed: %v %v", entries, err)
	}
}

// A link and a file can have the same stored text.
func TestSnapshotTellsLinksFromFilesWithTheSameText(t *testing.T) {
	db := testdb.Open(t)
	seedRuntimeFSRun(t, db, "run_kinds")
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	link, file := t.TempDir(), t.TempDir()
	writeTestLink(t, link, "entry", "target")
	writeTestFile(t, file, "entry", "target")
	if err := os.Chmod(filepath.Join(file, "entry"), trackedfs.LinkModeBits); err != nil {
		t.Fatal(err)
	}
	parent := ""
	for _, snapshot := range []struct{ id, root string }{{"link", link}, {"file", file}} {
		if _, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: snapshot.id, ParentSnapshotID: parent, RunID: "run_kinds", SnapshotKind: "attempt_result", RootPath: snapshot.root, CreatedAt: "2026-03-01T12:00:00Z"}); err != nil {
			t.Fatal(err)
		}
		parent = snapshot.id
	}
	for _, test := range []struct{ from, to, root, want string }{{"link", "file", link, trackedfs.TypeFile}, {"file", "link", file, trackedfs.TypeLink}} {
		var changes []string
		if err := store.VisitSnapshotDiff(ctx, test.from, test.to, func(entry SnapshotDiffEntry) error {
			changes = append(changes, entry.EntryType)
			return nil
		}); err != nil || len(changes) != 1 || changes[0] != test.want {
			t.Fatalf("%s to %s: changes=%v err=%v, want one %s", test.from, test.to, changes, err, test.want)
		}
		if changes, err := store.CountChangesAgainstSnapshot(ctx, test.root, test.to, FileRecord{}); err != nil || changes != 1 {
			t.Fatalf("%s against %s: %d changes, err=%v", test.from, test.to, changes, err)
		}
		if err := store.RestoreSnapshot(ctx, test.to, test.root, FileRecord{}); err != nil {
			t.Fatal(err)
		}
		if changes, err := store.CountChangesAgainstSnapshot(ctx, test.root, test.to, FileRecord{}); err != nil || changes != 0 {
			t.Fatalf("%s restored over %s: %d changes, err=%v", test.to, test.from, changes, err)
		}
	}
}

func TestRecoverMissingSnapshotBlobsReadsLinks(t *testing.T) {
	db := testdb.Open(t)
	seedRuntimeFSRun(t, db, "run_recover_link")
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source := t.TempDir()
	writeTestLink(t, source, "entry", "target")
	if _, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "link", RunID: "run_recover_link", SnapshotKind: "baseline", RootPath: source, CreatedAt: "2026-03-01T12:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	manifest, err := readTestManifest(store, "link")
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.blobPath(manifest["entry"].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverMissingSnapshotBlobs(ctx, "link", source); err != nil {
		t.Fatal(err)
	}
	restored := t.TempDir()
	if err := store.RestoreSnapshot(ctx, "link", restored, FileRecord{}); err != nil {
		t.Fatal(err)
	}
	assertTestLinks(t, restored, map[string]string{"entry": "target"})
}

// Resume relies on a folder having no changes right after it was saved.
func TestNoChangesAfterSavingAFileReplacedByALinkThatIsLeftOut(t *testing.T) {
	store, base := captureRestoreSecurityFixture(t, "run_left_out", "snap_base", "AGENTS.md")
	ctx := context.Background()
	root := t.TempDir()
	writeTestLink(t, root, "AGENTS.md", filepath.Join(t.TempDir(), "AGENTS.md"))
	saved, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "snap_saved", ParentSnapshotID: base, RunID: "run_left_out", SnapshotKind: "attempt_result", RootPath: root, CreatedAt: "2026-03-01T12:01:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if changes, err := store.CountChangesAgainstSnapshot(ctx, root, saved.SnapshotID, FileRecord{}); err != nil || changes != 0 {
		t.Fatalf("%d changes right after saving, err=%v", changes, err)
	}
	if err := store.RestoreSnapshot(ctx, saved.SnapshotID, root, FileRecord{}); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, root, "AGENTS.md", "canonicalcanonical")
}
