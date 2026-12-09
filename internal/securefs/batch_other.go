//go:build !darwin && !linux

package securefs

import (
	"io/fs"
	"os"
)

// SyncFileInBatch makes one of many files durable. On Windows a file sync
// already includes the drive's own cache.
func SyncFileInBatch(file *os.File) error { return file.Sync() }

// FlushBatch has nothing left to do, see SyncFileInBatch.
func (r *Root) FlushBatch() error { return nil }

// EnsureDirInBatch is EnsureDir for a folder of a batch.
func (r *Root) EnsureDirInBatch(path string, mode fs.FileMode) error { return r.EnsureDir(path, mode) }

// SyncDirInBatch is SyncDir for a folder of a batch.
func (r *Root) SyncDirInBatch(path string) error { return r.SyncDir(path) }
