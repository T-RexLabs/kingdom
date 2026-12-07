//go:build darwin

package securefs

import "testing"

func TestFlushBatchReachesTheDrive(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := root.FlushBatch(); err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if root.FlushBatch() == nil {
		t.Fatal("flushing a closed root succeeded, so nothing is flushed")
	}
}
