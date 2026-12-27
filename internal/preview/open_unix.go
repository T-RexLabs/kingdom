//go:build !windows

package preview

import (
	"fmt"
	"os"
	"syscall"
)

// openRegular opens name in root for reading only if it is a regular file.
// It opens without blocking, so a FIFO an agent left there cannot hold the
// preview, and checks what it opened.
func openRegular(root *os.Root, name string) (*os.File, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return regularOnly(file, name)
}

// folderIdentity names the folder object itself, so a folder that was
// removed and created again, without its installed packages, is told apart.
func folderIdentity(folder string) (string, error) {
	info, err := os.Stat(folder)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", nil
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), nil
}
