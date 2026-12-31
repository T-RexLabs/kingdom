package preview

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"kingdom/internal/processguardian"
)

// buildCaches are the generated folders a framework's dev server writes in
// its project folder. They are created before the server starts, because
// Linux and Windows grant only writable folders that exist. Git keeps no
// empty folder and snapshots skip them, so an unused one is invisible.
var buildCaches = []string{".next", ".nuxt", ".svelte-kit", ".turbo", ".parcel-cache"}

// createBuildCaches creates the build caches in relative, a folder inside the
// run's folder. Kingdom does this outside the sandbox, in a folder agents
// can change, so it goes through the folder itself and never follows a link
// out of it.
func createBuildCaches(folder, relative string) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return fmt.Errorf("open the run's folder: %w", err)
	}
	defer root.Close()
	for _, name := range buildCaches {
		path := filepath.Join(relative, name)
		if _, err := root.Lstat(path); err == nil {
			continue // The project has it, or a file by that name.
		}
		if err := root.Mkdir(path, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s for the preview: %w", path, err)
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
