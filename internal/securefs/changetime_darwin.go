package securefs

import (
	"strings"

	"golang.org/x/sys/unix"
)

func rootKeepsChangeTimes(root *Root) bool {
	if root == nil || root.fd < 0 {
		return false
	}
	var stat unix.Statfs_t
	if err := unix.Fstatfs(root.fd, &stat); err != nil {
		return false
	}
	return keepsChangeTimes(unix.ByteSliceToString(stat.Fstypename[:]))
}

// keepsChangeTimes lists the macOS file systems that maintain change times.
func keepsChangeTimes(fsType string) bool {
	switch strings.ToLower(fsType) {
	case "apfs", "hfs":
		return true
	}
	return false
}
