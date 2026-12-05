//go:build darwin || linux

package securefs

import "testing"

func TestTemporaryFoldersKeepChangeTimes(t *testing.T) {
	t.Parallel()
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if !root.KeepsChangeTimes() {
		t.Fatal("the test machine's temporary folder does not keep change times")
	}
}
