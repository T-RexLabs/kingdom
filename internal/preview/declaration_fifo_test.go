//go:build !windows

package preview

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO an agent leaves as kingdom.yaml cannot hold the preview's start.
func TestReadDeclarationRefusesAFIFO(t *testing.T) {
	workspace := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(workspace, DeclarationFile), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadDeclaration(workspace); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("a FIFO kingdom.yaml: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a FIFO kingdom.yaml held the read")
	}
}
