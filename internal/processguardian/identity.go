package processguardian

import (
	"fmt"
	"runtime"
	"strings"
)

// ProcessIdentityToken returns a token for the process generation that owns pid,
// so a recorded process can be told apart from a later one with the same PID.
func ProcessIdentityToken(pid int) (string, error) {
	if pid <= 0 {
		return "", fmt.Errorf("process id must be positive")
	}
	return processIdentityToken(pid)
}

// ProcessIdentityMatches reports whether pid still identifies the process
// generation represented by expected. A process that has exited is a clean
// mismatch; errors that prevent identity inspection remain errors.
func ProcessIdentityMatches(pid int, expected string) (bool, error) {
	expected = strings.TrimSpace(expected)
	if pid <= 0 || expected == "" {
		return false, nil
	}
	actual, err := processIdentityToken(pid)
	if err != nil {
		if processIdentityNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return processIdentityTokensMatch(actual, expected)
}

// Linux previously appended a launch or descriptor marker to its kernel
// identity. A matching kernel generation with a legacy marker is uncertain:
// the new implementation cannot prove the old marker, but it also cannot
// prove the recorded process has stopped.
func processIdentityTokensMatch(actual, expected string) (bool, error) {
	if actual == expected {
		return true, nil
	}
	if runtime.GOOS == "linux" {
		if marker, ok := strings.CutPrefix(expected, actual+":"); ok {
			if strings.HasPrefix(marker, "instance:") || strings.HasPrefix(marker, "fd:") {
				return false, fmt.Errorf("cannot verify a legacy Linux process identity while its recorded kernel generation exists")
			}
		}
	}
	return false, nil
}
