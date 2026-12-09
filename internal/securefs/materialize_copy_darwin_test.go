package securefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// copyRoutes are the routes a copy can take on macOS, each with a way to
// interrupt it during the copy: a clone, or the byte copy when cloning fails.
func copyRoutes() map[string]func(*testing.T, func()) {
	return map[string]func(*testing.T, func()){
		"clone": func(t *testing.T, interrupt func()) {
			refuseCopyData(t)
			clone := clonefileat
			t.Cleanup(func() { clonefileat = clone })
			clonefileat = func(srcFD int, src string, dstFD int, dst string, flags int) error {
				err := clone(srcFD, src, dstFD, dst, flags)
				interrupt()
				return err
			}
		},
		"bytes": func(t *testing.T, interrupt func()) {
			failClones(t, unix.ENOTSUP)
			interruptAfterCopyData(t, interrupt)
		},
	}
}

// The helpers below replace package seams, so their tests must not run in
// parallel.

func refuseCopyData(t *testing.T) {
	t.Helper()
	copyData := copyFileData
	t.Cleanup(func() { copyFileData = copyData })
	copyFileData = func(io.Writer, io.Reader) (int64, error) {
		t.Error("a file that can be cloned was copied byte by byte")
		return 0, errors.New("unexpected byte copy")
	}
}

func failClones(t *testing.T, err error) {
	t.Helper()
	clone := clonefileat
	t.Cleanup(func() { clonefileat = clone })
	clonefileat = func(int, string, int, string, int) error { return err }
}

func countClones(t *testing.T) *int {
	t.Helper()
	clone := clonefileat
	t.Cleanup(func() { clonefileat = clone })
	count := new(int)
	clonefileat = func(srcFD int, src string, dstFD int, dst string, flags int) error {
		*count++
		return clone(srcFD, src, dstFD, dst, flags)
	}
	return count
}

// writeCopySource writes a file with every mode bit a clone would carry and a
// time with nanoseconds, and returns its root and its path.
func writeCopySource(t *testing.T, name string) (*Root, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("saved "+name+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A clone drops setuid itself but keeps the sticky bit.
	if err := os.Chmod(path, 0o755|os.ModeSetuid|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2026, 12, 9, 8, 0, 0, 123456789, time.UTC)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	return openTestRoot(t, dir), path
}

// assertCopyOf checks that the file at copyPath is a plain copy of source: its
// bytes, its permissions without the other mode bits, its time to the
// nanosecond, no flags and no extended attributes, and independent of it.
func assertCopyOf(t *testing.T, copyPath, sourcePath string) {
	t.Helper()
	want, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(copyPath); err != nil || string(got) != string(want) {
		t.Fatalf("copy holds %q (%v), want %q", got, err, want)
	}
	var source, copied unix.Stat_t
	if err := unix.Lstat(sourcePath, &source); err != nil {
		t.Fatal(err)
	}
	if err := unix.Lstat(copyPath, &copied); err != nil {
		t.Fatal(err)
	}
	if copied.Mode != unix.S_IFREG|source.Mode&0o777 || copied.Flags != 0 || copied.Mtim != source.Mtim {
		t.Fatalf("copy has mode %o, flags %x and time %v; source mode %o and time %v", copied.Mode, copied.Flags, copied.Mtim, source.Mode, source.Mtim)
	}
	if size, err := unix.Llistxattr(copyPath, nil); err != nil || size != 0 {
		t.Fatalf("copy has %d bytes of extended attributes (%v)", size, err)
	}
	if err := os.WriteFile(copyPath, []byte("changed in the copy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(sourcePath); string(got) != string(want) {
		t.Fatalf("writing the copy changed the source to %q", got)
	}
}

func TestRegularCopyClonesAPlainFile(t *testing.T) {
	for name, copyFile := range map[string]func(*Root) func(context.Context, string, *Root, string, FileIdentity, os.FileMode) error{
		"materialize": func(r *Root) func(context.Context, string, *Root, string, FileIdentity, os.FileMode) error {
			return r.MaterializeRegularCopy
		},
		"replace": func(r *Root) func(context.Context, string, *Root, string, FileIdentity, os.FileMode) error {
			return r.ReplaceRegularCopy
		},
	} {
		t.Run(name, func(t *testing.T) {
			refuseCopyData(t)
			clones := countClones(t)
			source, sourcePath := writeCopySource(t, "tool.sh")
			entry, err := source.ReadEntry("tool.sh")
			if err != nil {
				t.Fatal(err)
			}
			destinationPath := t.TempDir()
			if err := copyFile(openTestRoot(t, destinationPath))(context.Background(), "nested/tool.sh", source, "tool.sh", entry.Identity, 0o755); err != nil {
				t.Fatal(err)
			}
			if *clones != 1 {
				t.Fatalf("cloned %d times, want once", *clones)
			}
			if entries, _ := os.ReadDir(filepath.Join(destinationPath, "nested")); len(entries) != 1 {
				t.Fatalf("copy left %v", entries)
			}
			assertCopyOf(t, filepath.Join(destinationPath, "nested", "tool.sh"), sourcePath)
		})
	}
}

// What cannot be cloned as a plain file is copied byte by byte, with the same
// result: a file with flags or extended attributes, and a volume that does not
// clone or is another one.
func TestRegularCopyCopiesBytesWhatItCannotClone(t *testing.T) {
	for _, reason := range []string{"flagged", "attributed", "volume does not clone", "other volume"} {
		t.Run(reason, func(t *testing.T) {
			source, sourcePath := writeCopySource(t, "file")
			switch reason {
			case "flagged":
				if err := unix.Chflags(sourcePath, unix.UF_NODUMP); err != nil {
					t.Fatal(err)
				}
			case "attributed":
				if err := unix.Setxattr(sourcePath, "user.note", []byte("builder data"), 0); err != nil {
					t.Fatal(err)
				}
			case "volume does not clone":
				failClones(t, unix.ENOTSUP)
			case "other volume":
				failClones(t, unix.EXDEV)
			}
			entry, err := source.ReadEntry("file")
			if err != nil {
				t.Fatal(err)
			}
			copied := 0
			copyData := copyFileData
			t.Cleanup(func() { copyFileData = copyData })
			copyFileData = func(dst io.Writer, src io.Reader) (int64, error) {
				copied++
				return copyData(dst, src)
			}
			destinationPath := t.TempDir()
			if err := openTestRoot(t, destinationPath).MaterializeRegularCopy(context.Background(), "file", source, "file", entry.Identity, 0o755); err != nil {
				t.Fatal(err)
			}
			if copied != 1 {
				t.Fatalf("copied bytes %d times, want once", copied)
			}
			if entries, _ := os.ReadDir(destinationPath); len(entries) != 1 {
				t.Fatalf("copy left %v", entries)
			}
			assertCopyOf(t, filepath.Join(destinationPath, "file"), sourcePath)
		})
	}
}

// The guarantee a clone rests on: a source that changed after the walk saw it,
// even just before it is cloned, is refused, and nothing is left.
func TestRegularCopyRefusesASourceChangedBeforeItIsCloned(t *testing.T) {
	refuseCopyData(t)
	source, sourcePath := writeCopySource(t, "file")
	entry, err := source.ReadEntry("file")
	if err != nil {
		t.Fatal(err)
	}
	clone := clonefileat
	t.Cleanup(func() { clonefileat = clone })
	clonefileat = func(srcFD int, src string, dstFD int, dst string, flags int) error {
		info, err := os.Stat(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sourcePath, []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(sourcePath, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		return clone(srcFD, src, dstFD, dst, flags)
	}
	destinationPath := t.TempDir()
	err = openTestRoot(t, destinationPath).MaterializeRegularCopy(context.Background(), "file", source, "file", entry.Identity, 0o755)
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("changed source copied: %v", err)
	}
	if entries, _ := os.ReadDir(destinationPath); len(entries) != 0 {
		t.Fatalf("refused copy left %v", entries)
	}
}

// A copy deeper than PATH_MAX cannot have its clone examined by path, so the
// file is copied byte by byte instead.
func TestRegularCopyBelowPathMaxCopiesBytes(t *testing.T) {
	source, sourcePath := writeCopySource(t, "file")
	entry, err := source.ReadEntry("file")
	if err != nil {
		t.Fatal(err)
	}
	destinationPath := t.TempDir()
	deep := ""
	for i := 0; i < 6; i++ {
		deep = filepath.Join(deep, fmt.Sprintf("%d%s", i, strings.Repeat("d", 199)))
	}
	if len(filepath.Join(destinationPath, deep, "file")) <= unix.PathMax {
		t.Fatal("the test folder is not deep enough")
	}
	destination := openTestRoot(t, destinationPath)
	if err := destination.EnsureDir(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	clones := countClones(t)
	if err := destination.MaterializeRegularCopy(context.Background(), deep+"/file", source, "file", entry.Identity, 0o755); err != nil {
		t.Fatal(err)
	}
	if *clones != 1 {
		t.Fatalf("tried %d clones, want one", *clones)
	}
	var got strings.Builder
	_, _, err = destination.CopyRegular(context.Background(), deep+"/file", &got)
	want, _ := os.ReadFile(sourcePath)
	if err != nil || got.String() != string(want) {
		t.Fatalf("deep copy holds %q (%v), want %q", got.String(), err, want)
	}
}
