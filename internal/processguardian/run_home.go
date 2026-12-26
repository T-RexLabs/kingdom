package processguardian

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"kingdom/internal/securefs"
)

// runHomeLocks serializes the creation of each run's home, so the parallel
// requests of one run share a single directory.
var runHomeLocks = directoryLocks{held: map[string]*directoryLock{}}

func runHomeHoldPath(runID string) string {
	return fmt.Sprintf("%s/%x.json", runHomeHolds, sha256.Sum256([]byte(runID)))
}

// RunHomesDirectory is where run homes live: in the user's cache folder, on
// disk and usually on the same volume as projects, so package managers can
// link from their caches instead of copying.
func RunHomesDirectory() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find the user cache folder for run homes: %w", err)
	}
	return filepath.Join(cache, "kingdom", "homes"), nil
}

// HoldRunHome returns the home directory that every request of runID shares,
// creating it in homes on the run's first request, and holds it for owner
// until ReleaseShellScratch. The run holds it until ReleaseRunHome. prepare,
// if set, fills a new home before any command can change it.
func HoldRunHome(runtimeRoot, homes, runID, owner string, prepare func(home string) error) (string, error) {
	if runtimeRoot == "" || !filepath.IsAbs(homes) || runID == "" || owner == "" {
		return "", fmt.Errorf("runtime root, homes folder, run and home owner are required")
	}
	hold := runHomeHoldPath(runID)
	unlock := runHomeLocks.lock(hold)
	defer unlock()
	path, err := existingRunHome(runtimeRoot, hold)
	if err != nil {
		return "", err
	}
	if path == "" {
		if path, err = createRunHome(runtimeRoot, homes, hold, runID, prepare); err != nil {
			return "", err
		}
	}
	if err := writeScratchRecord(runtimeRoot, requestHomeHoldPath(owner), "", path); err != nil {
		return "", fmt.Errorf("hold run home: %w", err)
	}
	return path, nil
}

// existingRunHome returns the run's held home, or "" when it has none. A hold
// whose directory is gone is released so a new home can be created.
func existingRunHome(runtimeRoot, hold string) (string, error) {
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return "", err
	}
	record, _, err := readScratchRecord(root, hold)
	root.Close()
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	home := record.Directories[0]
	parent, err := securefs.OpenRoot(filepath.Dir(home.Path))
	if err == nil {
		entry, entryErr := parent.ReadEntry(filepath.Base(home.Path))
		parent.Close()
		if entryErr == nil && entry.Type == securefs.EntryTypeDirectory && entry.Identity.Device == home.Device && entry.Identity.Inode == home.Inode {
			return home.Path, nil
		}
		err = entryErr
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("check run home: %w", err)
	}
	return "", releaseScratchRecord(context.Background(), runtimeRoot, hold)
}

func createRunHome(runtimeRoot, homes, hold, runID string, prepare func(string) error) (string, error) {
	if err := os.MkdirAll(homes, 0o700); err != nil {
		return "", fmt.Errorf("create run homes folder: %w", err)
	}
	created, err := os.MkdirTemp(homes, runHomePrefix)
	if err != nil {
		return "", fmt.Errorf("create run home: %w", err)
	}
	path, err := filepath.EvalSymlinks(created)
	if err == nil {
		err = securefs.ProtectCurrentUserOnlyPath(path)
	}
	if err == nil {
		err = createHomeFolders(path)
	}
	if err == nil && prepare != nil {
		err = prepare(path)
	}
	if err == nil {
		err = writeScratchRecord(runtimeRoot, hold, runID, path)
	}
	if err != nil {
		_ = os.RemoveAll(created)
		return "", fmt.Errorf("prepare run home: %w", err)
	}
	return path, nil
}

// createHomeFolders creates the folders a new home provides, before any
// command can replace one with a link. Commands are never given a host path
// to create later.
func createHomeFolders(home string) error {
	folders := []string{filepath.Join("AppData", "Roaming"), filepath.Join("AppData", "Local")}
	if runtime.GOOS != "windows" {
		folders = folders[:0]
		for _, folder := range sandboxHomeFolders {
			folders = append(folders, filepath.FromSlash(folder.leaf))
		}
	}
	for _, folder := range folders {
		if err := os.MkdirAll(filepath.Join(home, folder), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// ReleaseRunHome ends the run's hold on its home if ended, checked while no
// request of the run can take a hold, still reports the run over. The
// directory goes once no request or unproven command holds it.
func ReleaseRunHome(ctx context.Context, runtimeRoot, runID string, ended func(context.Context) (bool, error)) error {
	if runtimeRoot == "" || runID == "" || ended == nil {
		return fmt.Errorf("runtime root, run and end check are required")
	}
	hold := runHomeHoldPath(runID)
	unlock := runHomeLocks.lock(hold)
	defer unlock()
	if over, err := ended(ctx); err != nil || !over {
		return err
	}
	return releaseScratchRecord(ctx, runtimeRoot, hold)
}

// RunHomeOwners lists the runs that hold a home. A record that cannot be read
// is skipped; the others are still released.
func RunHomeOwners(runtimeRoot string) ([]string, error) {
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := root.ReadDir(runHomeHolds)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !scratchRecordName(entry.Name()) {
			continue
		}
		record, _, err := readScratchRecord(root, runHomeHolds+"/"+entry.Name())
		if err != nil {
			continue
		}
		if record.Run != "" && runHomeHoldPath(record.Run) == runHomeHolds+"/"+entry.Name() {
			runs = append(runs, record.Run)
		}
	}
	return runs, nil
}
