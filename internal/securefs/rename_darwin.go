//go:build darwin

package securefs

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameAtNoReplace(fromFD int, from string, toFD int, to string) error {
	return unix.RenameatxNp(fromFD, from, toFD, to, unix.RENAME_EXCL|unix.RENAME_NOFOLLOW_ANY)
}

// RenameNoReplace moves a file to a new name, and fails with fs.ErrExist
// when that name is taken instead of replacing what holds it.
func RenameNoReplace(from, to string) error {
	if err := unix.RenameatxNp(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
