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
)

const (
	lockName       = ".lock"
	downloadPrefix = ".download-"
	installPrefix  = ".install-"
)

// Install makes the pinned browser available under root and returns its
// executable. An existing install is used as it is, without the network.
// Concurrent installs, in this process or another, download once.
func Install(ctx context.Context, root string) (string, error) {
	rel, err := currentRelease()
	if err != nil {
		return "", err
	}
	return install(ctx, root, rel, http.DefaultClient)
}

func install(ctx context.Context, root string, rel release, client *http.Client) (string, error) {
	dir := rel.installDir(root)
	executable := rel.executable(dir)
	if installed(executable) {
		return executable, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("prepare browser folder: %w", err)
	}
	unlock, err := lockRoot(ctx, root)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another install may have finished while this one waited.
	if !installed(executable) {
		if err := installLocked(ctx, root, rel, client); err != nil {
			return "", err
		}
	}
	// Only the pinned version is kept: an earlier pin and whatever an
	// interrupted install left are removed.
	if err := removeAllBut(root, filepath.Base(dir)); err != nil {
		return "", err
	}
	return executable, nil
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
	if err := os.Rename(staging, rel.installDir(root)); err != nil {
		return fmt.Errorf("install browser: %w", err)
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
	// One byte more than the pin shows a body that is too long.
	size, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(response.Body, rel.pin.size+1))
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
	return file.Close()
}

// removeAllBut removes every entry of root except keep and the lock.
func removeAllBut(root, keep string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("read browser folder: %w", err)
	}
	for _, entry := range entries {
		if name := entry.Name(); name != keep && name != lockName {
			if err := os.RemoveAll(filepath.Join(root, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("remove old browser %s: %w", name, err)
			}
		}
	}
	return nil
}
