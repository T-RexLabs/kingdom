//go:build !darwin

package securefs

import "os"

// SyncFileInBatch makes one of many files durable. Outside macOS a file sync
// already includes the drive's own cache.
func SyncFileInBatch(file *os.File) error { return file.Sync() }

// FlushBatch has nothing left to do, see SyncFileInBatch.
func (r *Root) FlushBatch() error { return nil }
