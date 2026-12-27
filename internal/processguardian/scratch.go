package processguardian

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"kingdom/internal/securefs"
)

// A shell scratch directory is the temporary directory that the commands of
// one agent request share; a run home is the home directory that every
// request of one run shares. Each user of either holds a durable record of it:
// the run until it ends, a request from creation until it ends, and every
// command from before its release until it is proven stopped. A directory is
// removed with its last record.
const (
	commandScratchRecords = "provider-process-guards/shell-directories"
	shellScratchHolds     = commandScratchRecords + "/holds"
	runHomeHolds          = commandScratchRecords + "/runs"
)

// scratchLocks serializes the records of one scratch directory, so a release
// never removes a directory that a record written at the same moment names.
// Directories are independent: removing a large one delays no other request.
var scratchLocks = directoryLocks{held: map[string]*directoryLock{}}

type directoryLocks struct {
	mu   sync.Mutex
	held map[string]*directoryLock
}

type directoryLock struct {
	sync.Mutex
	users int
}

func (l *directoryLocks) lock(path string) (unlock func()) {
	l.mu.Lock()
	held := l.held[path]
	if held == nil {
		held = &directoryLock{}
		l.held[path] = held
	}
	held.users++
	l.mu.Unlock()
	held.Lock()
	return func() {
		held.Unlock()
		l.mu.Lock()
		if held.users--; held.users == 0 {
			delete(l.held, path)
		}
		l.mu.Unlock()
	}
}

// scratchRecord is one user's hold on its directories.
type scratchRecord struct {
	Directories []heldDirectory
	// Run names the run that a run home hold belongs to.
	Run string `json:",omitempty"`
}

type heldDirectory struct {
	Path   string
	Device uint64
	Inode  uint64
}

func commandScratchRecordPath(guardID string) string {
	return fmt.Sprintf("%s/%x.json", commandScratchRecords, sha256.Sum256([]byte(guardID)))
}

func shellScratchHoldPath(owner string) string {
	return fmt.Sprintf("%s/%x.json", shellScratchHolds, sha256.Sum256([]byte(owner)))
}

// requestHomeHoldPath is a request's hold on its run home, kept beside its
// scratch hold.
func requestHomeHoldPath(owner string) string { return shellScratchHoldPath(owner + "\x00home") }

// scratchRecordName matches the files records are written as. Anything else in
// a records directory, such as a write that a crash interrupted, is not one.
func scratchRecordName(name string) bool {
	digest, ok := strings.CutSuffix(name, ".json")
	_, err := hex.DecodeString(digest)
	return ok && len(digest) == 2*sha256.Size && err == nil
}

func validCommandScratchPath(path string) bool {
	name := filepath.Base(path)
	leaf, ok := strings.CutPrefix(name, shellScratchPrefix)
	if !ok {
		leaf, ok = strings.CutPrefix(name, runHomePrefix)
	}
	_, err := strconv.ParseUint(leaf, 10, 64)
	return ok && err == nil && filepath.IsAbs(path) && filepath.Clean(path) == path
}

const (
	shellScratchPrefix = "kingdom-shell-"
	runHomePrefix      = "kingdom-home-"
)

// CreateShellScratch creates the private scratch directory that every command
// of one agent request shares, held for owner until ReleaseShellScratch.
func CreateShellScratch(runtimeRoot, owner string) (string, error) {
	if runtimeRoot == "" || owner == "" {
		return "", fmt.Errorf("runtime root and scratch owner are required")
	}
	return createRequestDirectory(runtimeRoot, shellScratchHoldPath(owner), shellScratchPrefix, nil)
}

// CreateRequestHome gives a request a private home distinct from its scratch.
// ReleaseShellScratch ends both holds; live commands retain their own holds.
func CreateRequestHome(runtimeRoot, owner string) (string, error) {
	if runtimeRoot == "" || owner == "" {
		return "", fmt.Errorf("runtime root and home owner are required")
	}
	return createRequestDirectory(runtimeRoot, requestHomeHoldPath(owner), runHomePrefix, createHomeFolders)
}

func createRequestDirectory(runtimeRoot, hold, prefix string, prepare func(string) error) (string, error) {
	created, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", fmt.Errorf("create private shell directory: %w", err)
	}
	path, err := filepath.EvalSymlinks(created)
	if err == nil {
		err = securefs.ProtectCurrentUserOnlyPath(path)
	}
	if err == nil && prepare != nil {
		err = prepare(path)
	}
	if err == nil {
		err = writeScratchRecord(runtimeRoot, hold, "", path)
	}
	if err != nil {
		_ = os.RemoveAll(created)
		return "", fmt.Errorf("prepare private shell directory: %w", err)
	}
	return path, nil
}

// ReleaseShellScratch ends the request's hold on its scratch directory, and
// removes the directory unless a command not yet proven stopped still holds it.
func ReleaseShellScratch(ctx context.Context, runtimeRoot, owner string) error {
	if runtimeRoot == "" || owner == "" {
		return fmt.Errorf("runtime root and scratch owner are required")
	}
	return errors.Join(releaseScratchRecord(ctx, runtimeRoot, shellScratchHoldPath(owner)), releaseScratchRecord(ctx, runtimeRoot, requestHomeHoldPath(owner)))
}

// ReleaseCommandScratch ends a proven stopped command's hold on its scratch
// and run home, and removes each that nothing else holds. Recovery must
// select the guard from its durable ownership records.
func ReleaseCommandScratch(ctx context.Context, runtimeRoot, guardID string) error {
	if runtimeRoot == "" || guardID == "" {
		return fmt.Errorf("runtime root and guard id are required")
	}
	return releaseScratchRecord(ctx, runtimeRoot, commandScratchRecordPath(guardID))
}

// ReleaseStaleShellScratch releases the holds of requests that ended with an
// earlier process: no request outlives the service that prepared it. A
// directory that an unproven command still holds stays until recovery proves
// that command stopped.
func ReleaseStaleShellScratch(ctx context.Context, runtimeRoot string) error {
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return err
	}
	holds, err := root.ReadDir(shellScratchHolds)
	root.Close()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var releaseErr error
	for _, hold := range holds {
		if hold.Type().IsRegular() && scratchRecordName(hold.Name()) {
			releaseErr = errors.Join(releaseErr, releaseScratchRecord(ctx, runtimeRoot, shellScratchHolds+"/"+hold.Name()))
		}
	}
	return releaseErr
}

// recordCommandScratch holds the command's scratch and run home until the
// command is proven stopped, in one record.
func recordCommandScratch(runtimeRoot, guardID, scratch, home string) error {
	return writeScratchRecord(runtimeRoot, commandScratchRecordPath(guardID), "", scratch, home)
}

func writeScratchRecord(runtimeRoot, recordPath, run string, paths ...string) error {
	record := scratchRecord{Run: run}
	for _, path := range paths {
		if !validCommandScratchPath(path) {
			return fmt.Errorf("invalid managed shell scratch path")
		}
	}
	defer lockScratchDirectories(paths)()
	for _, path := range paths {
		parent, err := securefs.OpenRoot(filepath.Dir(path))
		if err != nil {
			return err
		}
		entry, err := parent.ReadEntry(filepath.Base(path))
		parent.Close()
		if err != nil {
			return err
		}
		if entry.Type != securefs.EntryTypeDirectory {
			return fmt.Errorf("managed shell scratch must be an ordinary directory")
		}
		record.Directories = append(record.Directories, heldDirectory{Path: path, Device: entry.Identity.Device, Inode: entry.Identity.Inode})
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.CreateRegularExact(recordPath, data, 0o600, 0o700); err != nil {
		return err
	}
	return root.SyncDir(filepath.Dir(recordPath))
}

// lockScratchDirectories takes the locks of paths in one order, so two
// records naming the same directories never wait on each other.
func lockScratchDirectories(paths []string) (unlock func()) {
	paths = slices.Clone(paths)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	unlocks := make([]func(), 0, len(paths))
	for _, path := range paths {
		unlocks = append(unlocks, scratchLocks.lock(path))
	}
	return func() {
		for _, unlock := range slices.Backward(unlocks) {
			unlock()
		}
	}
}

// releaseScratchRecord removes one record, and first each directory it names
// that no other record holds. A failed removal keeps the record to retry.
func releaseScratchRecord(ctx context.Context, runtimeRoot, recordPath string) error {
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	record, _, err := readScratchRecord(root, recordPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lockScratchDirectories(record.paths())()
	// Records never change, but another release of this one may have won.
	record, receipt, err := readScratchRecord(root, recordPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	held, err := scratchHeldElsewhere(root, recordPath)
	if err != nil {
		return err
	}
	for _, directory := range record.Directories {
		if !held[directory.identity()] {
			if err := removeRecordedScratch(ctx, directory); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	if err := root.RemoveRegularIfIdentity(recordPath, receipt); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (r scratchRecord) paths() []string {
	paths := make([]string, 0, len(r.Directories))
	for _, directory := range r.Directories {
		paths = append(paths, directory.Path)
	}
	return paths
}

func readScratchRecord(root *securefs.Root, recordPath string) (scratchRecord, securefs.FileIdentity, error) {
	data, receipt, err := root.ReadRegularIdentified(recordPath, 64<<10)
	if err != nil {
		return scratchRecord{}, securefs.FileIdentity{}, err
	}
	var record scratchRecord
	if err := json.Unmarshal(data, &record); err != nil || len(record.Directories) == 0 ||
		slices.ContainsFunc(record.Directories, func(directory heldDirectory) bool { return !validCommandScratchPath(directory.Path) }) {
		return scratchRecord{}, securefs.FileIdentity{}, fmt.Errorf("invalid managed shell scratch record")
	}
	return record, receipt, nil
}

// scratchHeldElsewhere returns the directories that records other than except
// hold.
func scratchHeldElsewhere(root *securefs.Root, except string) (map[[2]uint64]bool, error) {
	held := map[[2]uint64]bool{}
	for _, records := range []string{commandScratchRecords, shellScratchHolds, runHomeHolds} {
		entries, err := root.ReadDir(records)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			path := records + "/" + entry.Name()
			if !entry.Type().IsRegular() || !scratchRecordName(entry.Name()) || path == except {
				continue
			}
			// A record that cannot be read names no directory Kingdom could
			// recognize, so it holds none; it must not block every release.
			other, _, err := readScratchRecord(root, path)
			if err != nil {
				continue
			}
			for _, directory := range other.Directories {
				held[directory.identity()] = true
			}
		}
	}
	return held, nil
}

func (d heldDirectory) identity() [2]uint64 { return [2]uint64{d.Device, d.Inode} }

func removeRecordedScratch(ctx context.Context, record heldDirectory) error {
	parent, err := securefs.OpenRoot(filepath.Dir(record.Path))
	if err != nil {
		return err
	}
	entry, err := parent.ReadEntry(filepath.Base(record.Path))
	parent.Close()
	if err != nil {
		return err
	}
	if entry.Type != securefs.EntryTypeDirectory || entry.Identity.Device != record.Device || entry.Identity.Inode != record.Inode {
		return fmt.Errorf("managed shell scratch identity changed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return removeUnusedTree(record.Path)
}

// removeUnusedTree removes a scratch or home directory that nothing uses any
// more. Links inside are removed, never followed. Folders a tool left
// read-only, such as Go's module cache, are made writable first, through a
// root that keeps every change inside path even if a command a crash left
// running swaps a folder for a link.
func removeUnusedTree(path string) error {
	err := os.RemoveAll(path)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	_ = fs.WalkDir(root.FS(), ".", func(folder string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = root.Chmod(folder, 0o700)
		}
		return nil
	})
	root.Close()
	return os.RemoveAll(path)
}
