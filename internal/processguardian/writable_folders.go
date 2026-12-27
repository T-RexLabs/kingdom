package processguardian

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// writableWorkspaceFolders finds the folders of a read-only workspace that
// stay writable on a backend that grants paths rather than names: each
// folder with a writable name, outermost only, outside protected paths. Names
// match without regard to case, as on Windows file systems. Links are not
// followed.
func writableWorkspaceFolders(workspace string, names, protected []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var folders []string
	err := filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() || path == workspace {
			return nil
		}
		if slices.ContainsFunc(protected, func(guarded string) bool { return pathInside(guarded, path) }) {
			return filepath.SkipDir
		}
		if slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, entry.Name()) }) {
			folders = append(folders, path)
			return filepath.SkipDir
		}
		return nil
	})
	return folders, err
}
