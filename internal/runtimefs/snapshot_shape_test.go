package runtimefs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/providerlimits"
	"kingdom/internal/testutil/testdb"
)

func TestRestoreSnapshotFileToDirectory(t *testing.T) {
	db := testdb.Open(t)
	seedRuntimeFSRun(t, db, "run_shape")
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source := t.TempDir()
	writeTestFile(t, source, "module", "old file")
	writeTestFile(t, source, "unchanged.txt", "keep")
	parent := ""
	capture := func(id string) string {
		t.Helper()
		snapshot, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{
			SnapshotID: id, ParentSnapshotID: parent, RunID: "run_shape",
			SnapshotKind: "attempt_result", RootPath: source, CreatedAt: "2026-09-30T00:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		parent = snapshot.SnapshotID
		return parent
	}
	capture("base")
	if err := os.Remove(filepath.Join(source, "module")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, source, "module/new.go", "first result")
	first := capture("first")
	if err := os.Remove(filepath.Join(source, "module/new.go")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, source, "module/new.go/deep.txt", "nested result")
	nested := capture("nested")
	for n := 3; n <= providerlimits.SnapshotLineageDepth; n++ {
		capture(fmt.Sprintf("checkpoint_%d", n))
	}
	var compactedParent string
	if err := db.QueryRow(`SELECT COALESCE(parent_snapshot_id, '') FROM filesystem_snapshots WHERE snapshot_id = ?`, parent).Scan(&compactedParent); err != nil || compactedParent != "" {
		t.Fatalf("expected compacted lineage, parent=%q err=%v", compactedParent, err)
	}
	for _, snapshot := range []struct{ name, id, path, content string }{
		{"single", first, "module/new.go", "first result"},
		{"nested", nested, "module/new.go/deep.txt", "nested result"},
		{"compacted", parent, "module/new.go/deep.txt", "nested result"},
	} {
		for _, destination := range []string{"fresh", "baseline", "already_correct"} {
			t.Run(snapshot.name+"/"+destination, func(t *testing.T) {
				root := t.TempDir()
				switch destination {
				case "baseline":
					writeTestFile(t, root, "module", "old file")
				case "already_correct":
					writeTestFile(t, root, snapshot.path, snapshot.content)
				}
				for replay := 0; replay < 2; replay++ {
					if err := store.RestoreSnapshot(ctx, snapshot.id, root, FileRecord{}); err != nil {
						t.Fatalf("restore %d: %v", replay, err)
					}
					assertTestFile(t, root, snapshot.path, snapshot.content)
					assertTestFile(t, root, "unchanged.txt", "keep")
				}
			})
		}
	}
}

func TestRestoreSnapshotDirectoryToFile(t *testing.T) {
	db := testdb.Open(t)
	seedRuntimeFSRun(t, db, "run_reverse_shape")
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source := t.TempDir()
	writeTestFile(t, source, "module/old.go", "old child")
	base, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "base", RunID: "run_reverse_shape", SnapshotKind: "baseline", RootPath: source, CreatedAt: "2026-09-30T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "module/old.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "module")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, source, "module", "new file")
	result, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "result", ParentSnapshotID: base.SnapshotID, RunID: "run_reverse_shape", SnapshotKind: "attempt_result", RootPath: source, CreatedAt: "2026-09-30T00:00:01Z"})
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{source, t.TempDir()} {
		if err := store.RestoreSnapshot(ctx, result.SnapshotID, root, FileRecord{}); err != nil {
			t.Fatalf("restore directory-to-file result: %v", err)
		}
		assertTestFile(t, root, "module", "new file")
	}
}

// A failed attempt can leave a directory where the snapshot has a file.
func TestRestoreSnapshotReplacesDirectoryWithFile(t *testing.T) {
	store, snapshotID := captureRestoreSecurityFixture(t, "run_directory", "snap_directory", "file.txt")
	root, outside := t.TempDir(), t.TempDir()
	writeTestFile(t, outside, "guard.txt", "outside")
	writeTestFile(t, root, "file.txt/nested/new.go", "failed attempt")
	writeTestFile(t, root, "file.txt/node_modules/package/index.js", "installed")
	if err := os.Symlink(outside, filepath.Join(root, "file.txt", "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	for range 2 {
		if err := store.RestoreSnapshot(context.Background(), snapshotID, root, FileRecord{}); err != nil {
			t.Fatal(err)
		}
		assertTestFile(t, root, "file.txt", "canonicalcanonical")
	}
	assertTestFile(t, outside, "guard.txt", "outside")
}

func TestRestoreSnapshotKeepsDirectoryWhenItsFileIsCorrupt(t *testing.T) {
	store, snapshotID := captureRestoreSecurityFixture(t, "run_corrupt_directory", "snap_corrupt_directory", "file.txt")
	manifest, err := readTestManifest(store, snapshotID)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.blobPath(manifest["file.txt"].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("corruptedcorrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeTestFile(t, root, "file.txt/node_modules/kept.js", "kept")
	if err := store.RestoreSnapshot(context.Background(), snapshotID, root, FileRecord{}); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("restore error=%v, want digest mismatch", err)
	}
	assertTestFile(t, root, "file.txt/node_modules/kept.js", "kept")
}

// A filesystem that ignores case has one file for both names, so removing the
// name that is not saved must not take the saved file with it.
func TestRestoreSnapshotKeepsFileRenamedByCase(t *testing.T) {
	for _, names := range [][2]string{{"Readme.md", "README.md"}, {"Docs/guide.md", "docs/guide.md"}} {
		t.Run(names[0], func(t *testing.T) {
			store, before := captureRestoreSecurityFixture(t, "run_case", "snap_before", names[0])
			ctx := context.Background()
			renamed := t.TempDir()
			writeTestFile(t, renamed, names[1], "canonicalcanonical")
			after, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "snap_after", ParentSnapshotID: before, RunID: "run_case", SnapshotKind: "attempt_result", RootPath: renamed, CreatedAt: "2026-03-01T12:01:00Z"})
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			for _, step := range []struct{ snapshotID, path string }{{before, names[0]}, {after.SnapshotID, names[1]}, {before, names[0]}} {
				if err := store.RestoreSnapshot(ctx, step.snapshotID, root, FileRecord{}); err != nil {
					t.Fatal(err)
				}
				assertTestFile(t, root, step.path, "canonicalcanonical")
			}
		})
	}
}

// The snapshot records that file.txt was deleted, and a later attempt created a
// directory with that name.
func TestRestoreSnapshotRemovesDirectoryInPlaceOfDeletedFile(t *testing.T) {
	store, baseID := captureRestoreSecurityFixture(t, "run_deleted", "snap_base", "file.txt")
	ctx := context.Background()
	root := t.TempDir()
	writeTestFile(t, root, "kept.txt", "kept")
	deleted, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "snap_deleted", ParentSnapshotID: baseID, RunID: "run_deleted", SnapshotKind: "attempt_result", RootPath: root, CreatedAt: "2026-03-01T12:01:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "file.txt/new.go", "failed attempt")
	if err := store.RestoreSnapshot(ctx, deleted.SnapshotID, root, FileRecord{}); err != nil {
		t.Fatal(err)
	}
	if changes, err := store.CountChangesAgainstSnapshot(ctx, root, deleted.SnapshotID, FileRecord{}); err != nil || changes != 0 {
		t.Fatalf("restored workspace has %d changes, err=%v", changes, err)
	}
	assertTestFile(t, root, "kept.txt", "kept")
}

func TestSnapshotIndexLiveDescendants(t *testing.T) {
	db := testdb.Empty(t)
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	index, err := store.newWorkspaceIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	for _, entry := range []SnapshotEntry{
		{Path: "module/child", EntryType: "file"},
		{Path: "module-more/child", EntryType: "file"},
		{Path: "deleted/child", EntryType: "delete"},
		{Path: "wild_%/child", EntryType: "file"},
	} {
		if err := index.put(ctx, 0, entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.put(ctx, 1, SnapshotEntry{Path: "other/child", EntryType: "file"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"module", true}, {"mod", false}, {"module/child", false},
		{"module-more", true}, {"deleted", false}, {"other", false},
		{"wild_%", true}, {"wild", false}, {"wildXX", false},
	} {
		got, err := index.hasLiveDescendant(ctx, 0, tc.path)
		if err != nil || got != tc.want {
			t.Errorf("hasLiveDescendant(%q) = %v, %v; want %v", tc.path, got, err, tc.want)
		}
	}
}
