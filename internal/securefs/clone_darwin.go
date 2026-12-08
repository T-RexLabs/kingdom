//go:build darwin

package securefs

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// CanCloneInto reports whether files of this root can be cloned into dst: both
// are on one volume, and that volume clones. It asks the volume the way
// clonefile(2) documents, by cloning an empty probe file in dst, and leaves
// nothing behind.
func (r *Root) CanCloneInto(dst *Root) bool {
	if r == nil || dst == nil || r.fd < 0 || dst.fd < 0 {
		return false
	}
	var source, target unix.Stat_t
	if unix.Fstat(r.fd, &source) != nil || unix.Fstat(dst.fd, &target) != nil || source.Dev != target.Dev {
		return false
	}
	probe, err := stagingName()
	if err != nil {
		return false
	}
	fd, err := unix.Openat(dst.fd, probe, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return false
	}
	_ = unix.Close(fd)
	defer func() { _ = unix.Unlinkat(dst.fd, probe, 0) }()
	clone := probe + "-clone"
	if err := unix.Clonefileat(dst.fd, probe, dst.fd, clone, unix.CLONE_NOFOLLOW); err != nil {
		return false
	}
	_ = unix.Unlinkat(dst.fd, clone, 0)
	return true
}

// CloneInto clones the file or link name of this root into dst under the same
// name. The clone shares the file's data until either is written, and keeps
// its mode and modification time. A link is cloned as a link and never
// followed. Folders are not cloned: clonefile(2) strongly discourages it.
func (r *Root) CloneInto(name string, dst *Root) error {
	if r == nil || dst == nil || r.fd < 0 || dst.fd < 0 {
		return fmt.Errorf("secure root is closed")
	}
	components, err := splitRelativePath(name)
	if err != nil {
		return err
	}
	if len(components) != 1 {
		return fmt.Errorf("clone needs a name in the root, got %q", name)
	}
	var stat unix.Stat_t
	if err := unix.Fstatat(r.fd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("clone %q: %w", name, err)
	}
	if stat.Mode&unix.S_IFMT == unix.S_IFDIR {
		return fmt.Errorf("clone %q: %w", name, errors.ErrUnsupported)
	}
	if err := unix.Clonefileat(r.fd, name, dst.fd, name, unix.CLONE_NOFOLLOW); err != nil {
		return fmt.Errorf("clone %q: %w", name, err)
	}
	return nil
}
