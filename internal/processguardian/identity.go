package processguardian

import (
	"fmt"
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
	return actual == expected, nil
}
