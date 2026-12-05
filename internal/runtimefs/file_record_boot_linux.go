package runtimefs

import (
	"os"
	"strings"
)

// currentBoot names this boot of the machine.
func currentBoot() (string, bool) {
	id, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || strings.TrimSpace(string(id)) == "" {
		return "", false
	}
	return strings.TrimSpace(string(id)), true
}
