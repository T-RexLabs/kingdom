//go:build darwin

package securefs

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// SyncFileInBatch hands one of many files to the drive, ahead of anything
// written later. A name given to the file afterwards can therefore never
// outlive its content. The file is durable once FlushBatch has returned.
// File.Sync would empty the drive's own cache for every file, which is slow.
func SyncFileInBatch(file *os.File) error {
	for {
		_, err := unix.FcntlInt(file.Fd(), unix.F_BARRIERFSYNC, 0)
		switch {
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.ENOTSUP):
			// Some volumes, such as network shares, have no barrier.
			return file.Sync()
		default:
			return err
		}
	}
}

// FlushBatch makes every file synced with SyncFileInBatch on the root's volume
// durable, together with its directory entry.
func (r *Root) FlushBatch() error {
	directory, err := openDirectoryFile(r, "")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

// EnsureDirInBatch is EnsureDir for a folder of a batch.
func (r *Root) EnsureDirInBatch(path string, mode fs.FileMode) error { return r.EnsureDir(path, mode) }

// SyncDirInBatch is SyncDir for a folder of a batch.
func (r *Root) SyncDirInBatch(path string) error { return r.SyncDir(path) }

// batchSyncs hands each file of a batch to the drive, and its folders.
func batchSyncs() (func(*os.File) error, func(int) error) { return SyncFileInBatch, unix.Fsync }
