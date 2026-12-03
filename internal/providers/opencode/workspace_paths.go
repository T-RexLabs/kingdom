package opencode

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// resolveWorkspacePath returns where a path really is after following links,
// and refuses a place outside the workspace. The path does not have to exist:
// a new file belongs to its nearest existing parent.
func resolveWorkspacePath(workspace, path string) (root, resolved string, err error) {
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
	if !pathWithin(root, resolved) {
		return "", "", fmt.Errorf("%s is outside the workspace; use a path inside %s", path, workspace)
	}
	return root, resolved, nil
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

// checkFileTool decides whether a stock file tool may use its paths. OpenCode
// runs these tools on the host and compares paths only as text.
func checkFileTool(workspace, tool string, paths []string) error {
	if paths == nil {
		return fmt.Errorf("a file tool call must report its paths")
	}
	for _, path := range paths {
		// OpenCode expands a home directory, and on Windows it translates rooted
		// paths without a drive. Only a spelling both sides read alike is checked.
		if path == "~" || strings.HasPrefix(path, "~/") || (path != "" && !filepath.IsAbs(path) && !filepath.IsLocal(path)) {
			return fmt.Errorf("%s is not a path inside the workspace; use a path inside %s", path, workspace)
		}
		root, resolved, err := checkFileToolPath(workspace, tool, path)
		if err != nil {
			return err
		}
		if tool != "read" {
			continue
		}
		// With a read, OpenCode also loads every AGENTS.md up to the workspace.
		for directory := resolved; ; directory = filepath.Dir(directory) {
			instructions := filepath.Join(directory, "AGENTS.md")
			if _, err := os.Stat(instructions); err == nil {
				if _, _, err := checkFileToolPath(workspace, tool, instructions); err != nil {
					return fmt.Errorf("%s cannot be read because its instructions are loaded with it: %w", path, err)
				}
			}
			if directory == root {
				break
			}
		}
	}
	return nil
}

func checkFileToolPath(workspace, tool, path string) (root, resolved string, err error) {
	root, resolved, err = resolveWorkspacePath(workspace, path)
	if err != nil {
		return "", "", err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(relative, string(filepath.Separator))
	// Names are compared without case, as filesystems may.
	names := func(name string) bool {
		return slices.ContainsFunc(parts, func(part string) bool { return strings.EqualFold(part, name) })
	}
	if names(".kingdom") {
		return "", "", fmt.Errorf("%s belongs to Kingdom and is not available", path)
	}
	if names(".git") && slices.Contains([]string{"write", "edit", "patch"}, tool) {
		return "", "", fmt.Errorf("%s is Git metadata and cannot be changed", path)
	}
	return root, resolved, nil
}
