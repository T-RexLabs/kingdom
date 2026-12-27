package preview

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// shellCommand runs a declared command in the system cmd.exe, the only shell
// the Windows sandbox starts. It expands %PORT%.
func shellCommand(command string) (string, []string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(system, "cmd.exe"), []string{"/d", "/s", "/c", command}, nil
}
