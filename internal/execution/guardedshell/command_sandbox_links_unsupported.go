//go:build !darwin && !linux && !windows

package guardedshell

import (
	"fmt"
	"io/fs"
)

func checkSandboxFileLinks(string, fs.DirEntry) error {
	return fmt.Errorf("shell workspace file inspection is unsupported on this platform")
}
