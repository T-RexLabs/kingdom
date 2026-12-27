package preview

import (
	"fmt"
	"os"
	"path/filepath"

	"kingdom/internal/processguardian"
)

// buildCaches are the generated folders a framework's dev server writes in
// its project folder. They are created before the server starts, because
// Linux and Windows grant only writable folders that exist. Git keeps no
// empty folder and snapshots skip them, so an unused one is invisible.
var buildCaches = []string{".next", ".nuxt", ".svelte-kit", ".turbo", ".parcel-cache"}

func createBuildCaches(directory string) error {
	for _, name := range buildCaches {
		path := filepath.Join(directory, name)
		if _, err := os.Lstat(path); err == nil {
			continue // The project has it, or a file by that name.
		}
		if err := os.Mkdir(path, 0o755); err != nil && !os.IsExist(err) {
			return fmt.Errorf("create %s for the preview: %w", name, err)
		}
	}
	return nil
}

// createStateDir makes a server's private home and scratch.
func createStateDir(root, instanceID string) (stateDir, home, scratch string, err error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", "", "", fmt.Errorf("create the preview folders: %w", err)
	}
	stateDir = filepath.Join(root, instanceID)
	home, scratch = filepath.Join(stateDir, "home"), filepath.Join(stateDir, "scratch")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		return "", "", "", fmt.Errorf("create the preview folders: %w", err)
	}
	for _, folder := range []string{home, scratch} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			return "", "", "", fmt.Errorf("create the preview folders: %w", err)
		}
	}
	if err := processguardian.CreateHomeFolders(home); err != nil {
		return "", "", "", fmt.Errorf("create the preview home: %w", err)
	}
	if stateDir, err = filepath.EvalSymlinks(stateDir); err != nil {
		return "", "", "", err
	}
	return stateDir, filepath.Join(stateDir, "home"), filepath.Join(stateDir, "scratch"), nil
}
