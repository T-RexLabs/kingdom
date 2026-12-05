package securefs

import "testing"

func TestOnlyKnownMacFileSystemsKeepChangeTimes(t *testing.T) {
	t.Parallel()
	for fsType, want := range map[string]bool{"apfs": true, "hfs": true, "exfat": false, "msdos": false, "smbfs": false, "nfs": false, "macfuse": false, "osxfuse": false, "webdav": false, "": false} {
		if got := keepsChangeTimes(fsType); got != want {
			t.Errorf("keepsChangeTimes(%q) = %v, want %v", fsType, got, want)
		}
	}
}
