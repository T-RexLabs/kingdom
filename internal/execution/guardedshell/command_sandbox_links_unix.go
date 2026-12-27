//go:build darwin || linux

package guardedshell

import (
	"fmt"
	"io/fs"
	"syscall"
)

func checkSandboxFileLinks(path string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return fmt.Errorf("shell workspace file %q must have one link", path)
	}
	return nil
}
