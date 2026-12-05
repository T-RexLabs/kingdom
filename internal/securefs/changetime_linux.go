package securefs

import "golang.org/x/sys/unix"

// zfsSuperMagic is ZFS on Linux, which x/sys/unix does not name.
const zfsSuperMagic = 0x2fc12fc1

func rootKeepsChangeTimes(root *Root) bool {
	if root == nil || root.fd < 0 {
		return false
	}
	var stat unix.Statfs_t
	if err := unix.Fstatfs(root.fd, &stat); err != nil {
		return false
	}
	return keepsChangeTimes(int64(stat.Type))
}

// keepsChangeTimes lists the Linux file systems that maintain change times.
func keepsChangeTimes(fsType int64) bool {
	switch fsType {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.TMPFS_MAGIC, unix.F2FS_SUPER_MAGIC, zfsSuperMagic:
		return true
	}
	return false
}
