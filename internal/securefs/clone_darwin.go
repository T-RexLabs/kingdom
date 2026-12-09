//go:build darwin

package securefs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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
// clone shares the file's data until either is written, and keeps its
// permissions and modification time, so it is the file a copy of its bytes
// would make. A file is plain without flags, apart from the file system's own
// compression, and without extended attributes. Anything else, links and
// folders included, is refused with ErrNotPlain and nothing is made:
// clonefile(2) would carry its flags and attributes, and strongly discourages
// cloning folders.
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
	stat, err := cloneRegularAt(r.fd, name, dst.fd, name, dst.name)
	if err != nil {
		return FileIdentity{}, err
	}
	return fileIdentity(stat), nil
}

// clonefileat is clonefileat(2), replaceable by tests. Tests that replace it
// must not run in parallel.
var clonefileat = unix.Clonefileat

// errAttributesUnreachable reports a clone whose attributes its path cannot
// reach: the path is longer than PATH_MAX, or no longer leads to the clone.
var errAttributesUnreachable = errors.New("clone attributes are unreachable by path")

// cloneRegularAt clones the plain file name in srcFD to dstName in dstFD, whose
// folder is dstDir, as CloneInto describes, and removes the clone it refuses.
// It returns the source's status once it was cloned.
func cloneRegularAt(srcFD int, name string, dstFD int, dstName, dstDir string) (unix.Stat_t, error) {
	plain := func(stat unix.Stat_t) bool {
		return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Flags&^unix.UF_COMPRESSED == 0
	}
	var stat unix.Stat_t
	if err := unix.Fstatat(srcFD, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return unix.Stat_t{}, fmt.Errorf("clone %q: %w", name, err)
	}
	if !plain(stat) {
		return unix.Stat_t{}, fmt.Errorf("clone %q: %w", name, ErrNotPlain)
	}
	if err := clonefileat(srcFD, name, dstFD, dstName, unix.CLONE_NOFOLLOW); err != nil {
		return unix.Stat_t{}, fmt.Errorf("clone %q: %w", name, err)
	}
	refuse := func(err error) (unix.Stat_t, error) {
		_ = unix.Unlinkat(dstFD, dstName, 0)
		return unix.Stat_t{}, fmt.Errorf("clone %q: %w", name, err)
	}
	if err := unix.Fstatat(srcFD, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return refuse(err)
	}
	if !plain(stat) {
		return refuse(ErrNotPlain)
	}
	// A clone has its source's attributes. macOS has no descriptor-relative
	// listxattr that does not open the file, and opening every file is what
	// cloning avoids, so the clone is examined by its path in dstDir, which only
	// the caller writes.
	size, err := unix.Llistxattr(filepath.Join(dstDir, dstName), nil)
	if errors.Is(err, unix.ENAMETOOLONG) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
		return refuse(errAttributesUnreachable)
	}
	if err != nil {
		return refuse(err)
	}
	if size > 0 {
		return refuse(ErrNotPlain)
	}
	// A clone keeps every mode bit, such as the sticky bit; a copy keeps only
	// the permissions.
	if stat.Mode&(unix.S_ISUID|unix.S_ISGID|unix.S_ISVTX) != 0 {
		if err := unix.Fchmodat(dstFD, dstName, uint32(stat.Mode&0o777), unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return refuse(err)
		}
	}
	return stat, nil
}

// cloneRegular is the clone that copyRegular tries first: the file at
// sourcePath, which must still have the identity expected, is cloned to a
// staging name and published at path like any copy. It reports false, with
// nothing made, when the file cannot be cloned: it is not plain, the volume
// does not clone or is another one, or the clone's attributes cannot be read
// by its path. The source is never opened.
func (r *Root) cloneRegular(ctx context.Context, path string, source *Root, sourcePath string, expected FileIdentity, dirMode fs.FileMode, level durability) (bool, error) {
	sourceFD, leaf, err := openParent(source, sourcePath, false, 0)
	if err != nil {
		return false, err
	}
	defer unix.Close(sourceFD)
	stagingFD, relativePath, err := openStagingParent(r, path)
	if err != nil {
		return false, err
	}
	defer unix.Close(stagingFD)
	components, err := splitRelativePath(path)
	if err != nil {
		return false, err
	}
	// The staging folder is the part of path above relativePath.
	stagingDir := filepath.Join(append([]string{r.name}, components[:len(components)-len(strings.Split(relativePath, "/"))]...)...)
	tempName, err := stagingName()
	if err != nil {
		return false, err
	}
	stat, err := cloneRegularAt(sourceFD, leaf, stagingFD, tempName, stagingDir)
	switch {
	case errors.Is(err, ErrNotPlain), errors.Is(err, errAttributesUnreachable), errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EXDEV):
		return false, nil
	case err != nil:
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = unix.Unlinkat(stagingFD, tempName, 0)
		}
	}()
	if fileIdentity(stat) != expected {
		return false, fmt.Errorf("source %q: %w", sourcePath, ErrIdentityMismatch)
	}
	syncFile, syncDirectory := level.syncs()
	if syncFile != nil {
		fd, err := unix.Openat(stagingFD, tempName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return false, fmt.Errorf("open copied file %q: %w", path, err)
		}
		file := os.NewFile(uintptr(fd), tempName)
		err = syncFile(file)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return false, fmt.Errorf("sync copied file %q: %w", path, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := publishStagedAt(stagingFD, tempName, relativePath, path, dirMode, syncDirectory); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}
