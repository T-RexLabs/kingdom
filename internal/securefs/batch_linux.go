//go:build linux

package securefs

import (
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// SyncFileInBatch hands one of many files to the drive. On Linux nothing is
// done per file: FlushBatch writes the whole file system back at once.
func SyncFileInBatch(*os.File) error { return nil }

// FlushBatch makes every file and folder of the batch durable, on the root's
// file system. syncfs(2) gives what fsync(2) of each of them would, and since
// Linux 5.8 it reports a write that failed after the root was opened.
func (r *Root) FlushBatch() error {
	return unix.Syncfs(r.fd)
}

// EnsureDirInBatch is EnsureDir for a folder of a batch. It is durable once
// FlushBatch has returned.
func (r *Root) EnsureDirInBatch(path string, mode fs.FileMode) error {
	return ensureRootDirWithSync(r, path, mode, nil)
}

// SyncDirInBatch makes the entries of a folder of the batch durable once
// FlushBatch has returned, which on Linux needs nothing more.
func (r *Root) SyncDirInBatch(string) error { return nil }

// batchSyncs leaves a batch's files and folders to FlushBatch.
func batchSyncs() (func(*os.File) error, func(int) error) { return nil, nil }
