package opencode

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/execution/workspacepaths"
)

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
			target, err := filepath.EvalSymlinks(instructions)
			// OpenCode skips instructions of a folder that contains the workspace.
			if err == nil && !workspacepaths.Within(filepath.Dir(target), root) {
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
	root, resolved, err = workspacepaths.Resolve(workspace, path)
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
	if registered, _ := agenttools.Lookup(tool); names(".git") && registered.ChangesWorkspace {
		return "", "", fmt.Errorf("%s is Git metadata and cannot be changed", path)
	}
	return root, resolved, nil
}

var ignoreFileNames = []string{".gitignore", ".ignore", ".rgignore"}

// checkSearchIgnoreFiles refuses a search that would use a linked ignore file
// from outside the workspace. Ripgrep follows such links, and what a result
// leaves out tells what the file contains.
func checkSearchIgnoreFiles(workspace string, paths []string) error {
	for _, path := range paths {
		root, resolved, err := workspacepaths.Resolve(workspace, path)
		if err != nil {
			return err
		}
		check := func(file string) error {
			if _, err := os.Stat(file); err != nil {
				return nil // Ripgrep cannot open it either.
			}
			if _, _, err := checkFileToolPath(workspace, "read", file); err != nil {
				return fmt.Errorf("%s cannot be searched because of a linked ignore file: %w", path, err)
			}
			return nil
		}
		// Ignore files above the searched directory apply to it as well.
		for directory := resolved; directory != root; {
			directory = filepath.Dir(directory)
			for _, name := range ignoreFileNames {
				if err := check(filepath.Join(directory, name)); err != nil {
					return err
				}
			}
		}
		err = filepath.WalkDir(resolved, func(file string, entry fs.DirEntry, err error) error {
			if err != nil || entry.Type()&fs.ModeSymlink == 0 {
				return nil // Ripgrep skips what it cannot list.
			}
			if slices.Contains(ignoreFileNames, strings.ToLower(entry.Name())) {
				return check(file)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
