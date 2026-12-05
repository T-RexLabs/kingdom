package runtimefs

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// currentBoot names this boot of the machine.
func currentBoot() (string, bool) {
	boot, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%d.%06d", boot.Sec, boot.Usec), true
}
