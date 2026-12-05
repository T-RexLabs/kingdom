package securefs

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestOnlyKnownLinuxFileSystemsKeepChangeTimes(t *testing.T) {
	t.Parallel()
	for fsType, want := range map[int64]bool{
		unix.EXT4_SUPER_MAGIC: true, unix.XFS_SUPER_MAGIC: true, unix.BTRFS_SUPER_MAGIC: true, unix.TMPFS_MAGIC: true,
		unix.FUSE_SUPER_MAGIC: false, unix.NFS_SUPER_MAGIC: false, unix.SMB2_SUPER_MAGIC: false, unix.MSDOS_SUPER_MAGIC: false, unix.EXFAT_SUPER_MAGIC: false,
	} {
		if got := keepsChangeTimes(fsType); got != want {
			t.Errorf("keepsChangeTimes(%#x) = %v, want %v", fsType, got, want)
		}
	}
}
