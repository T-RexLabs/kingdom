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
	commandScratchRecords = "provider-process-guards/scratch"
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

type commandScratchRecord struct {
	Path   string
	Device uint64
	Inode  uint64
	// Run names the run that a run home hold belongs to.
	Run string `json:",omitempty"`
}

func commandScratchRecordPath(guardID string) string {
	return fmt.Sprintf("%s/%x.json", commandScratchRecords, sha256.Sum256([]byte(guardID)))
}

func shellScratchHoldPath(owner string) string {
	return fmt.Sprintf("%s/%x.json", shellScratchHolds, sha256.Sum256([]byte(owner)))
}

// commandHomeRecordPath and requestHomeHoldPath are a command's and a
// request's holds on their run home, kept beside their scratch holds.
func commandHomeRecordPath(guardID string) string {
	return commandScratchRecordPath(guardID + "\x00home")
}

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
	created, err := os.MkdirTemp("", shellScratchPrefix)
	if err != nil {
		return "", fmt.Errorf("create shell scratch directory: %w", err)
	}
	path, err := filepath.EvalSymlinks(created)
	if err == nil {
		err = securefs.ProtectCurrentUserOnlyPath(path)
	}
	if err == nil {
		err = writeScratchRecord(runtimeRoot, shellScratchHoldPath(owner), path, "")
	}
	if err != nil {
		_ = os.Remove(created)
		return "", fmt.Errorf("prepare shell scratch directory: %w", err)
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
// directory, and removes the directory if nothing else holds it. Recovery must
// select the guard from its durable ownership records.
func ReleaseCommandScratch(ctx context.Context, runtimeRoot, guardID string) error {
	if runtimeRoot == "" || guardID == "" {
		return fmt.Errorf("runtime root and guard id are required")
	}
	return errors.Join(releaseScratchRecord(ctx, runtimeRoot, commandScratchRecordPath(guardID)), releaseScratchRecord(ctx, runtimeRoot, commandHomeRecordPath(guardID)))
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
// command is proven stopped.
func recordCommandScratch(runtimeRoot, guardID, scratch, home string) error {
	if err := writeScratchRecord(runtimeRoot, commandScratchRecordPath(guardID), scratch, ""); err != nil {
		return err
	}
	return writeScratchRecord(runtimeRoot, commandHomeRecordPath(guardID), home, "")
}

func writeScratchRecord(runtimeRoot, recordPath, path, run string) error {
	if !validCommandScratchPath(path) {
		return fmt.Errorf("invalid managed shell scratch path")
	}
	defer scratchLocks.lock(path)()
	parent, err := securefs.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	entry, err := parent.ReadEntry(filepath.Base(path))
	if err != nil {
		return err
	}
	if entry.Type != securefs.EntryTypeDirectory {
		return fmt.Errorf("managed shell scratch must be an ordinary directory")
	}
	data, err := json.Marshal(commandScratchRecord{Path: path, Device: entry.Identity.Device, Inode: entry.Identity.Inode, Run: run})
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

// releaseScratchRecord removes one record, and first the directory it names
// when no other record holds it. A failed removal keeps the record to retry.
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
	defer scratchLocks.lock(record.Path)()
	// Records never change, but another release of this one may have won.
	record, receipt, err := readScratchRecord(root, recordPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	held, err := scratchHeldElsewhere(root, record, recordPath)
	if err != nil {
		return err
	}
	if !held {
		if err := removeRecordedScratch(ctx, record); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := root.RemoveRegularIfIdentity(recordPath, receipt); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func readScratchRecord(root *securefs.Root, recordPath string) (commandScratchRecord, securefs.FileIdentity, error) {
	data, receipt, err := root.ReadRegularIdentified(recordPath, 64<<10)
	if err != nil {
		return commandScratchRecord{}, securefs.FileIdentity{}, err
	}
	var record commandScratchRecord
	if err := json.Unmarshal(data, &record); err != nil || !validCommandScratchPath(record.Path) {
		return commandScratchRecord{}, securefs.FileIdentity{}, fmt.Errorf("invalid managed shell scratch record")
	}
	return record, receipt, nil
}

// scratchHeldElsewhere reports whether a record other than except names the
// same directory.
func scratchHeldElsewhere(root *securefs.Root, record commandScratchRecord, except string) (bool, error) {
	for _, directory := range []string{commandScratchRecords, shellScratchHolds, runHomeHolds} {
		entries, err := root.ReadDir(directory)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			path := directory + "/" + entry.Name()
			if !entry.Type().IsRegular() || !scratchRecordName(entry.Name()) || path == except {
				continue
			}
			other, _, err := readScratchRecord(root, path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return false, err
			}
			if other.Device == record.Device && other.Inode == record.Inode {
				return true, nil
			}
		}
	}
	return false, nil
}

func removeRecordedScratch(ctx context.Context, record commandScratchRecord) error {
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
// more: every command that used it is proven stopped and only the current
// user can reach it, so nothing changes it during removal. Links inside are
// removed, never followed. Folders a tool left read-only, such as Go's module
// cache, are made writable first.
func removeUnusedTree(path string) error {
	err := os.RemoveAll(path)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	_ = filepath.WalkDir(path, func(folder string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(folder, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}
