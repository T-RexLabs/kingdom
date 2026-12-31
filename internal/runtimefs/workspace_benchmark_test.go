package runtimefs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/testutil/testdb"
)

// Keep both sizes: their ratio distinguishes repeated scans from linear work.
func BenchmarkWorkspaceMetadata(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			db := testdb.Open(b)
			store, err := NewStore(db, b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			seedRuntimeFSRun(b, db, "benchmark")
			root := b.TempDir()
			for i := range count {
				writeTestFile(b, root, fmt.Sprintf("file-%06d", i), "")
			}
			ctx := context.Background()
			if _, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: "base", RunID: "benchmark", SnapshotKind: "baseline", RootPath: root, CreatedAt: "2026-03-01T12:00:00Z"}); err != nil {
				b.Fatal(err)
			}
			b.Run("Count", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if n, err := store.CountChangesAgainstSnapshot(ctx, root, "base", FileRecord{}); err != nil || n != 0 {
						b.Fatalf("count=%d error=%v", n, err)
					}
				}
			})
			// Snapshot IDs must stay unique across the database this size
			// shares, which -count and -cpu run Capture against again.
			captures := 0
			b.Run("Capture", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					captures++
					if _, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: fmt.Sprintf("capture-%d", captures), RunID: "benchmark", SnapshotKind: "baseline", RootPath: root, CreatedAt: "2026-03-01T12:00:00Z"}); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Restore", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if err := store.RestoreSnapshot(ctx, "base", root, FileRecord{}); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Diff", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					visited := 0
					if err := store.VisitSnapshotDiff(ctx, "", "base", func(SnapshotDiffEntry) error { visited++; return nil }); err != nil || visited != count {
						b.Fatalf("diff count=%d error=%v", visited, err)
					}
				}
			})
		})
	}
}

// Exercise tombstones that remain in the lineage after files become directories.
// Restoring an already-correct target isolates metadata lookup and verification.
func BenchmarkSnapshotShapeRestore(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			db := testdb.Open(b)
			store, err := NewStore(db, b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			seedRuntimeFSRun(b, db, "benchmark_shape")
			root := b.TempDir()
			for i := range count {
				writeTestFile(b, root, fmt.Sprintf("module-%06d", i), "")
			}
			ctx := context.Background()
			capture := func(id, parent string) {
				b.Helper()
				if _, err := store.CaptureSnapshot(ctx, CaptureSnapshotRequest{SnapshotID: id, ParentSnapshotID: parent, RunID: "benchmark_shape", SnapshotKind: "attempt_result", RootPath: root, CreatedAt: "2026-09-30T00:00:00Z"}); err != nil {
					b.Fatal(err)
				}
			}
			capture("base", "")
			for i := range count {
				name := fmt.Sprintf("module-%06d", i)
				if err := os.Remove(filepath.Join(root, name)); err != nil {
					b.Fatal(err)
				}
				writeTestFile(b, root, name+"/child.txt", "")
			}
			capture("result", "base")
			b.ReportAllocs()
			for b.Loop() {
				if err := store.RestoreSnapshot(ctx, "result", root, FileRecord{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
