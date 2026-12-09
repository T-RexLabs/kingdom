//go:build darwin || linux

package securefs

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A written file keeps the exact modification time it was given, so a file
// written from a snapshot entry has the entry's own time.
func TestWrittenFilesKeepTheirTimeToTheNanosecond(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	root := openUnixTestRoot(t, path)
	modified := time.Unix(1796769032, 484573073)
	produce := func(w io.Writer) error { _, err := w.Write([]byte("saved")); return err }
	if err := root.MaterializeRegularFrom(context.Background(), "nested/file", produce, 0o644, 0o755, modified); err != nil {
		t.Fatal(err)
	}
	if err := root.ReplaceRegular("replaced", []byte("saved"), 0o644, 0o755, modified); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nested/file", "replaced"} {
		info, err := os.Stat(filepath.Join(path, name))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(modified) {
			t.Errorf("%s has time %d, want %d", name, info.ModTime().UnixNano(), modified.UnixNano())
		}
	}
}

func openUnixTestRoot(t *testing.T, path string) *Root {
	t.Helper()
	root, err := OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}
