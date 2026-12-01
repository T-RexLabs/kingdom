package processguardian

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"kingdom/internal/securefs"
)

const commandScratchRecords = "provider-process-guards/scratch"

type commandScratchRecord struct {
	Path   string
	Device uint64
	Inode  uint64
}

func commandScratchRecordPath(guardID string) string {
	return fmt.Sprintf("%s/%x.json", commandScratchRecords, sha256.Sum256([]byte(guardID)))
}

func validCommandScratchPath(path string) bool {
	leaf, ok := strings.CutPrefix(filepath.Base(path), "kingdom-shell-")
	_, err := strconv.ParseUint(leaf, 10, 64)
	return ok && err == nil && filepath.IsAbs(path) && filepath.Clean(path) == path
}

func recordCommandScratch(runtimeRoot, guardID, path string) error {
	if !validCommandScratchPath(path) {
		return fmt.Errorf("invalid managed shell scratch path")
	}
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
	data, err := json.Marshal(commandScratchRecord{Path: path, Device: entry.Identity.Device, Inode: entry.Identity.Inode})
	if err != nil {
		return err
	}
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.CreateRegularExact(commandScratchRecordPath(guardID), data, 0o600, 0o700); err != nil {
		return err
	}
	return root.SyncDir(commandScratchRecords)
}

// RemoveCommandScratch removes the recorded directory of a proven stopped
// command. Recovery must select the guard from its durable ownership records.
func RemoveCommandScratch(ctx context.Context, runtimeRoot, guardID string) error {
	if runtimeRoot == "" || guardID == "" {
		return fmt.Errorf("runtime root and guard id are required")
	}
	root, err := securefs.OpenRoot(runtimeRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	path := commandScratchRecordPath(guardID)
	data, receipt, err := root.ReadRegularIdentified(path, 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var record commandScratchRecord
	if err := json.Unmarshal(data, &record); err != nil || !validCommandScratchPath(record.Path) {
		return fmt.Errorf("invalid managed shell scratch record")
	}
	if err := removeRecordedScratch(ctx, record); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := root.RemoveRegularIfIdentity(path, receipt); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func removeRecordedScratch(ctx context.Context, record commandScratchRecord) error {
	parent, err := securefs.OpenRoot(filepath.Dir(record.Path))
	if err != nil {
		return err
	}
	defer parent.Close()
	leaf := filepath.Base(record.Path)
	entry, err := parent.ReadEntry(leaf)
	if err != nil {
		return err
	}
	if entry.Type != securefs.EntryTypeDirectory || entry.Identity.Device != record.Device || entry.Identity.Inode != record.Inode {
		return fmt.Errorf("managed shell scratch identity changed")
	}
	return parent.RemoveTree(ctx, leaf, 256)
}
