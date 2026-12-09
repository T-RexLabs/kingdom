package runtimefs

import "golang.org/x/sys/unix"

// currentBoot names this boot of the machine.
func currentBoot() (string, bool) {
	id, err := unix.Sysctl("kern.bootsessionuuid")
	return id, err == nil && id != ""
}
