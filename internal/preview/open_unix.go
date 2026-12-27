//go:build !windows

package preview

import (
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
