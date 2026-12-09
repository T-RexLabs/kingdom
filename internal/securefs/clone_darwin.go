//go:build darwin

package securefs

import (
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// CanCloneInto reports whether files of this root can be cloned into dst: both
// are on one volume, and that volume clones. clonefile(2) documents asking the
// volume with getattrlist(2), which Go reaches only through cgo or the
// deprecated syscall(2). This asks it with the documented ENOTSUP instead, by
// cloning an empty probe file in dst, and leaves nothing behind.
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

// CloneInto clones the plain regular file name of this root into dst under the
// same name, and returns the identity the file had once it was cloned. The
// clone shares the file's data until either is written, and keeps its mode and
// modification time, so it is the file a copy of its bytes would make. A file
// is plain without flags, apart from the file system's own compression, and
// without extended attributes. Anything else, links and folders included, is
// refused with ErrNotPlain and nothing is made: clonefile(2) would carry its
// flags and attributes, and strongly discourages cloning folders.
//
// A file that changed while it was cloned has another identity afterwards,
// because no program can set a change time back; the caller compares it with
// the identity whose content it knows.
func (r *Root) CloneInto(name string, dst *Root) (FileIdentity, error) {
	if r == nil || dst == nil || r.fd < 0 || dst.fd < 0 {
		return FileIdentity{}, fmt.Errorf("secure root is closed")
	}
	components, err := splitRelativePath(name)
	if err != nil {
		return FileIdentity{}, err
	}
	if len(components) != 1 {
		return FileIdentity{}, fmt.Errorf("clone needs a name in the root, got %q", name)
	}
	plain := func(stat unix.Stat_t) bool {
		return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Flags&^unix.UF_COMPRESSED == 0
	}
	var stat unix.Stat_t
	if err := unix.Fstatat(r.fd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return FileIdentity{}, fmt.Errorf("clone %q: %w", name, err)
	}
	if !plain(stat) {
		return FileIdentity{}, fmt.Errorf("clone %q: %w", name, ErrNotPlain)
	}
	if err := unix.Clonefileat(r.fd, name, dst.fd, name, unix.CLONE_NOFOLLOW); err != nil {
		return FileIdentity{}, fmt.Errorf("clone %q: %w", name, err)
	}
	refuse := func(err error) (FileIdentity, error) {
		_ = unix.Unlinkat(dst.fd, name, 0)
		return FileIdentity{}, fmt.Errorf("clone %q: %w", name, err)
	}
	if err := unix.Fstatat(r.fd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return refuse(err)
	}
	if !plain(stat) {
		return refuse(ErrNotPlain)
	}
	// A clone has its source's attributes. macOS has no descriptor-relative
	// listxattr that does not open the file, and opening every file is what
	// cloning avoids, so the clone is examined by its path in dst, which only
	// the caller writes.
	size, err := unix.Llistxattr(filepath.Join(dst.name, name), nil)
	if err != nil {
		return refuse(err)
	}
	if size > 0 {
		return refuse(ErrNotPlain)
	}
	return fileIdentity(stat), nil
}
