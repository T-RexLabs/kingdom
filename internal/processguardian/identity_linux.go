//go:build linux

package processguardian

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// processIdentityToken combines the boot with the process start time. Both
// belong to the kernel, so they survive exec, cannot be changed by the process,
// and stay readable until it is reaped.
func processIdentityToken(pid int) (string, error) {
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("read linux boot id: %w", err)
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", fmt.Errorf("read process stat: %w", err)
	}
	startTicks, err := linuxProcessStartTicks(stat)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(bootID)) + ":" + strconv.FormatUint(startTicks, 10), nil
}

func linuxProcessStartTicks(stat []byte) (uint64, error) {
	// The command name can contain spaces and parentheses.
	closing := strings.LastIndex(string(stat), ")")
	if closing < 0 {
		return 0, fmt.Errorf("invalid process stat")
	}
	fields := strings.Fields(string(stat[closing+1:]))
	if len(fields) <= 19 {
		return 0, fmt.Errorf("incomplete process stat")
	}
	startTicks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || startTicks == 0 {
		return 0, fmt.Errorf("invalid process start ticks")
	}
	return startTicks, nil
}

// A process reaped between opening and reading its stat file returns ESRCH.
func processIdentityNotFound(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}
