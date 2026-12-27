// Package workspacepaths resolves tool paths against a prepared workspace.
package workspacepaths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Resolve follows links and refuses paths outside the workspace. A new file
// belongs to its nearest existing parent.
func Resolve(workspace, path string) (root, resolved string, err error) {
	root, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", "", fmt.Errorf("resolve workspace: %w", err)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	resolved, err = resolveNewPath(filepath.Clean(path))
	if err != nil {
		return "", "", fmt.Errorf("resolve workspace path: %w", err)
	}
	if !Within(root, resolved) {
		return "", "", fmt.Errorf("%s is outside the workspace; use a path inside %s", path, workspace)
	}
	return root, resolved, nil
}

// Directory resolves an existing working directory inside the workspace.
func Directory(workspace, directory string) (string, error) {
	_, resolved, err := Resolve(workspace, directory)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("inspect managed command directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("managed command directory is not a directory: %s", directory)
	}
	return resolved, nil
}

// resolveNewPath follows links like EvalSymlinks, but accepts missing trailing
// components. A link to a missing target is refused, because writing to it
// would create the target.
func resolveNewPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !os.IsNotExist(err) {
		return resolved, err
	}
	if _, statErr := os.Lstat(path); statErr == nil {
		return "", fmt.Errorf("%s is a link to a missing target", path)
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}
	parent, err := resolveNewPath(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

// Within reports lexical containment, including equality. Resolve paths first
// when symbolic links can affect containment.
func Within(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
