package browserinstall

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	lockName       = ".lock"
	downloadPrefix = ".download-"
	installPrefix  = ".install-"
)

// Installation is an installed browser in use. Its version stays installed
// while the installation is open, even when another Kingdom installs a newer
// pin into the same folder.
type Installation struct {
	Executable string
	// inUse holds a shared lock on the version's folder.
	inUse *os.File
}

// Close lets a later install remove this version once nothing else uses it.
func (i *Installation) Close() error { return i.inUse.Close() }

// Install makes the pinned browser available under root and keeps it while
// the returned installation is open. An existing install is used as it is,
// without the network. Concurrent installs, in this process or another,
// download once. Versions no open installation uses are removed.
func Install(ctx context.Context, root string) (*Installation, error) {
	rel, err := currentRelease()
	if err != nil {
		return nil, err
	}
	return install(ctx, root, rel, http.DefaultClient)
}

func install(ctx context.Context, root string, rel release, client *http.Client) (*Installation, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("prepare browser folder: %w", err)
	}
	unlock, err := lockRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dir := rel.installDir(root)
	executable := rel.executable(dir)
	if !installed(executable) {
		if err := installLocked(ctx, root, rel, client); err != nil {
			return nil, err
		}
	}
	// No pruning runs while this install holds the root lock, so the
	// version is still there when its use begins.
	inUse, err := lockInUse(dir, false)
	if err != nil {
		return nil, fmt.Errorf("use browser %s: %w", filepath.Base(dir), err)
	}
	if err := prune(root, filepath.Base(dir)); err != nil {
		_ = inUse.Close()
		return nil, err
	}
	return &Installation{Executable: executable, inUse: inUse}, nil
}

func installed(executable string) bool {
	info, err := os.Stat(executable)
	return err == nil && info.Mode().IsRegular()
}

// installLocked downloads and unpacks the release. The final rename commits
// the install, so an interrupted one leaves only temporary entries behind.
func installLocked(ctx context.Context, root string, rel release, client *http.Client) error {
	archive, err := download(ctx, root, rel, client)
	if err != nil {
		return err
	}
	defer os.Remove(archive)
	staging, err := os.MkdirTemp(root, installPrefix)
	if err != nil {
		return fmt.Errorf("prepare browser install: %w", err)
	}
	defer os.RemoveAll(staging)
	if err := unpack(archive, staging); err != nil {
		return err
	}
	if !installed(rel.executable(staging)) {
		return fmt.Errorf("the browser archive has no %s", filepath.Base(rel.executable(staging)))
	}
	// The files reach the disk before the rename commits them, so a power
	// loss cannot leave a committed install with empty files.
	if err := syncTree(staging); err != nil {
		return fmt.Errorf("save browser install: %w", err)
	}
	if err := os.Rename(staging, rel.installDir(root)); err != nil {
		return fmt.Errorf("install browser: %w", err)
	}
	if err := syncDir(root); err != nil {
		return fmt.Errorf("save browser install: %w", err)
	}
	return nil
}

// download saves the archive under root and verifies it is the pinned one
// before anything reads it.
func download(ctx context.Context, root string, rel release, client *http.Client) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.url, nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "", networkError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download browser: %s answered %s", rel.url, response.Status)
	}
	file, err := os.CreateTemp(root, downloadPrefix)
	if err != nil {
		return "", fmt.Errorf("prepare browser download: %w", err)
	}
	keep := false
	defer func() {
		_ = file.Close()
		if !keep {
			_ = os.Remove(file.Name())
		}
	}()
	digest := sha256.New()
	saved := &recordingWriter{w: file}
	// One byte more than the pin shows a body that is too long.
	size, err := io.Copy(io.MultiWriter(saved, digest), io.LimitReader(response.Body, rel.pin.size+1))
	if saved.err != nil {
		return "", fmt.Errorf("save browser download: %w", saved.err)
	}
	if err != nil {
		return "", networkError(ctx, err)
	}
	if size != rel.pin.size {
		return "", fmt.Errorf("%w: %d bytes, want %d", ErrIntegrity, size, rel.pin.size)
	}
	if sum := hex.EncodeToString(digest.Sum(nil)); sum != rel.pin.sha256 {
		return "", fmt.Errorf("%w: SHA-256 %s, want %s", ErrIntegrity, sum, rel.pin.sha256)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("save browser download: %w", err)
	}
	keep = true
	return file.Name(), nil
}

// networkError keeps a cancellation as it is and marks every other transport
// failure as ErrOffline.
func networkError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %w", ErrOffline, err)
}

// unpack extracts the verified archive into dir. It accepts only folders and
// regular files inside dir.
func unpack(archive, dir string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open browser archive: %w", err)
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if err := unpackEntry(entry, dir); err != nil {
			return fmt.Errorf("unpack browser archive entry %q: %w", entry.Name, err)
		}
	}
	return nil
}

func unpackEntry(entry *zip.File, dir string) error {
	name := filepath.FromSlash(entry.Name)
	if !filepath.IsLocal(name) {
		return errors.New("the path leaves the install folder")
	}
	target := filepath.Join(dir, name)
	mode := entry.Mode()
	switch {
	case mode.IsDir():
		return os.MkdirAll(target, 0o755)
	case !mode.IsRegular():
		return fmt.Errorf("unsupported entry type %s", mode.Type())
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	source, err := entry.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	// Only the executable bits come from the archive.
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644|mode.Perm()&0o111)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, source); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// prune removes what interrupted installs left and every other version that
// no open installation uses. The caller holds the root lock.
func prune(root, keep string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("read browser folder: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(root, name)
		switch {
		case name == keep || name == lockName:
		case strings.HasPrefix(name, downloadPrefix) || strings.HasPrefix(name, installPrefix):
			if err := os.RemoveAll(path); err != nil {
				return fmt.Errorf("remove an interrupted browser install: %w", err)
			}
		case entry.IsDir():
			if err := removeUnused(path); err != nil {
				return fmt.Errorf("remove old browser %s: %w", name, err)
			}
		}
	}
	return nil
}

// removeUnused removes an old version unless an open installation uses it.
func removeUnused(dir string) error {
	unused, err := lockInUse(dir, true)
	if errors.Is(err, errInUse) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unused.Close()
	return os.RemoveAll(dir)
}

// syncTree flushes every folder of a tree to the disk; unpack syncs the files.
func syncTree(dir string) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		return syncDir(path)
	})
}

func syncDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

// recordingWriter keeps the first write error, so a full disk is not
// mistaken for a failed download.
type recordingWriter struct {
	w   io.Writer
	err error
}

func (r *recordingWriter) Write(p []byte) (int, error) {
	n, err := r.w.Write(p)
	if err != nil && r.err == nil {
		r.err = err
	}
	return n, err
}
