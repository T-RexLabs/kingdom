package provider

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"kingdom/internal/trackedfs"
)

// ErrWorkspacePathDenied is an intentional denial. A recursive search may
// omit such an entry, but must not ignore a broken workspace binding.
var ErrWorkspacePathDenied = errors.New("workspace path denied")

// WorkspaceAccess ties native tool authority to the prepared directory, not
// merely its name. The host supplies the narrower node-specific tool set.
type WorkspaceAccess struct {
	attempt, invocation, role, nodeClass string
	path                                 string
	directory                            fs.FileInfo
	tools                                []string
}

func NewWorkspaceAccess(req ExecuteRequest, nodeClass string, tools []string) (*WorkspaceAccess, error) {
	if req.AttemptID == "" || req.InvocationID == "" || req.Agent == "" || nodeClass == "" || !filepath.IsAbs(req.WorkspacePath) {
		return nil, fmt.Errorf("workspace access requires an exact invocation, role, node class, and absolute path")
	}
	path := filepath.Clean(req.WorkspacePath)
	directory, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect prepared workspace: %w", err)
	}
	if !directory.IsDir() {
		return nil, fmt.Errorf("prepared workspace must be a non-symlink directory")
	}
	return &WorkspaceAccess{
		attempt: req.AttemptID, invocation: req.InvocationID, role: req.Agent,
		nodeClass: nodeClass, path: path, directory: directory, tools: slices.Clone(tools),
	}, nil
}

// Check verifies the request binding and the identity of the directory opened
// by the caller. Directory metadata may change as tools do their work.
func (a *WorkspaceAccess) Check(req ExecuteRequest, directory fs.FileInfo) error {
	if a == nil || a.attempt != req.AttemptID || a.invocation != req.InvocationID || a.role != req.Agent || a.path != filepath.Clean(req.WorkspacePath) {
		return fmt.Errorf("request does not match its prepared workspace access")
	}
	if directory == nil || !directory.IsDir() || !os.SameFile(a.directory, directory) {
		return fmt.Errorf("prepared workspace directory has changed")
	}
	return nil
}

func (a *WorkspaceAccess) NodeClass() string { return a.nodeClass }

func (a *WorkspaceAccess) AllowsTool(tool string) bool { return slices.Contains(a.tools, tool) }

// AuthorizePath checks a validated workspace-relative path before admission.
func (a *WorkspaceAccess) AuthorizePath(tool, path string) error {
	if !a.AllowsTool(tool) || trackedfs.IsProtectedRelativePath(strings.ToLower(path)) {
		return ErrWorkspacePathDenied
	}
	return nil
}
