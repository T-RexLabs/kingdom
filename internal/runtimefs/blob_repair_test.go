package runtimefs

import (
	"context"
	"io"
	"os"
	"testing"

	"kingdom/internal/testutil/testdb"
)

// A batch can leave a blob under its name without its bytes when the machine
// stops before the flush. The next capture must store the bytes again.
func TestCaptureSnapshotReplacesABlobThatDoesNotMatchItsName(t *testing.T) {
	for name, damage := range map[string]string{
		"empty":       "",
		"other bytes": "corrupt bytes!!", // the same length as the content
	} {
		t.Run(name, func(t *testing.T) {
			db := testdb.Open(t)
			store, err := NewStore(db, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			seedRuntimeFSRun(t, db, "run_repair")
			root := t.TempDir()
			writeTestFile(t, root, "file.txt", "content of file")
			capture := func(id string) error {
				_, err := store.CaptureSnapshot(context.Background(), CaptureSnapshotRequest{SnapshotID: id, RunID: "run_repair", SnapshotKind: "baseline", RootPath: root, CreatedAt: "2026-12-09T12:00:00Z"})
				return err
			}
			if err := capture("first"); err != nil {
				t.Fatal(err)
			}
			manifest, err := readTestManifest(store, "first")
			if err != nil {
				t.Fatal(err)
			}
			blobID := manifest["file.txt"].BlobID
			blob, err := store.blobPath(blobID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(blob, []byte(damage), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := capture("second"); err != nil {
				t.Fatalf("capture over a damaged blob: %v", err)
			}
			if _, err := store.CopyBlob(context.Background(), blobID, io.Discard); err != nil {
				t.Fatalf("the damaged blob was not replaced: %v", err)
			}
		})
	}
}
