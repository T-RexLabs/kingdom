package processguardian

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// The first six extra descriptors are reserved for the sandbox control, relay,
// info, standard error, and seccomp streams. Mount descriptors follow them.
const linuxFirstBindFD = 9

type linuxSandboxBind struct {
	Path   string
	Device uint64
	Inode  uint64
}

func pinLinuxSandboxWorkspace(workspace string) (*os.File, error) {
	root, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := openLinuxMountDirectory(root, strings.TrimPrefix(workspace, "/"))
	if err != nil {
		return nil, fmt.Errorf("pin Bubblewrap workspace %q: %w", workspace, err)
	}
	return file, nil
}

func linuxSandboxWorkspaceBinds(workspaceFile *os.File, workspace string, pins []string) ([]string, []linuxSandboxBind, []*os.File, error) {
	files := []*os.File{workspaceFile}
	for _, path := range pins {
		relative, err := filepath.Rel(workspace, path)
		if err != nil {
			closeFiles(files[1:]...)
			return nil, nil, nil, err
		}
		file, err := openLinuxMountDirectory(workspaceFile, relative)
		if err != nil {
			closeFiles(files[1:]...)
			return nil, nil, nil, fmt.Errorf("pin Bubblewrap protected ancestor %q: %w", path, err)
		}
		files = append(files, file)
	}
	var args []string
	var binds []linuxSandboxBind
	for index, path := range append([]string{workspace}, pins...) {
		var stat unix.Stat_t
		if err := unix.Fstat(int(files[index].Fd()), &stat); err != nil {
			closeFiles(files[1:]...)
			return nil, nil, nil, fmt.Errorf("identify Bubblewrap bind source %q: %w", path, err)
		}
		binds = append(binds, linuxSandboxBind{Path: path, Device: uint64(stat.Dev), Inode: stat.Ino})
		args = append(args, "--bind-fd", strconv.Itoa(linuxFirstBindFD+index), path)
	}
	return args, binds, files, nil
}

func openLinuxMountDirectory(root *os.File, path string) (*os.File, error) {
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW
	parent := int(root.Fd())
	fd := parent
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			if fd != parent {
				_ = unix.Close(fd)
			}
			return nil, fmt.Errorf("invalid mount component %q", part)
		}
		next, err := unix.Openat(fd, part, flags, 0)
		if fd != parent {
			_ = unix.Close(fd)
		}
		if err != nil {
			return nil, err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), path), nil
}

func validateLinuxSandboxBinds(binds []linuxSandboxBind) error {
	if len(binds) == 0 {
		return fmt.Errorf("Bubblewrap workspace bind identity is missing")
	}
	root, err := os.Open("/")
	if err != nil {
		return err
	}
	defer root.Close()
	for _, bind := range binds {
		file, err := openLinuxMountDirectory(root, strings.TrimPrefix(bind.Path, "/"))
		if err != nil {
			return fmt.Errorf("inspect mounted Bubblewrap path %q: %w", bind.Path, err)
		}
		var stat unix.Stat_t
		err = unix.Fstat(int(file.Fd()), &stat)
		_ = file.Close()
		if err != nil {
			return fmt.Errorf("identify mounted Bubblewrap path %q: %w", bind.Path, err)
		}
		if stat.Ino != bind.Inode || uint64(stat.Dev) != bind.Device {
			return fmt.Errorf("Bubblewrap mount identity changed for %q", bind.Path)
		}
	}
	return nil
}
