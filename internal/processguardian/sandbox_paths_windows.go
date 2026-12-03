package processguardian

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

func pinWindowsSandboxProtectedAncestors(spec *SandboxSpec) ([]windows.Handle, error) {
	workspace, err := windowsSandboxDirectory(spec.Workspace)
	if err != nil {
		return nil, err
	}
	var ancestors []string
	seen := make(map[string]bool)
	for _, protected := range spec.ProtectedPaths {
		if !windowsSandboxWithin(workspace, protected) {
			continue
		}
		for parent := filepath.Dir(protected); !strings.EqualFold(workspace, parent) && windowsSandboxWithin(workspace, parent); parent = filepath.Dir(parent) {
			key := strings.ToLower(parent)
			if seen[key] {
				break
			}
			seen[key] = true
			ancestors = append(ancestors, parent)
		}
	}
	slices.SortFunc(ancestors, func(left, right string) int {
		return strings.Compare(strings.ToLower(left), strings.ToLower(right))
	})

	var handles []windows.Handle
	for _, ancestor := range ancestors {
		handle, err := openWindowsSandboxPinnedDirectory(ancestor)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			continue
		}
		if err != nil {
			closeWindowsSandboxProtectedAncestors(handles)
			return nil, fmt.Errorf("protect sandbox directory entry %q: %w", ancestor, err)
		}
		handles = append(handles, handle)
	}
	return handles, nil
}

func openWindowsSandboxPinnedDirectory(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// A host-only directory handle without FILE_SHARE_DELETE prevents rename
	// or removal of the directory itself while other entries remain writable.
	const access = windows.FILE_LIST_DIRECTORY | windows.FILE_READ_ATTRIBUTES
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	handle, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return 0, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(handle)
		return 0, errors.New("protected ancestor must be an ordinary directory")
	}
	return handle, nil
}

func closeWindowsSandboxProtectedAncestors(handles []windows.Handle) {
	for _, handle := range handles {
		_ = windows.CloseHandle(handle)
	}
}
