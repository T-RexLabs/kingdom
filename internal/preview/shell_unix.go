//go:build !windows

package preview

// shellCommand runs a declared command in the sandbox's shell, which
// expands $PORT.
func shellCommand(command string) (string, []string, error) {
	return "/bin/sh", []string{"-c", command}, nil
}
