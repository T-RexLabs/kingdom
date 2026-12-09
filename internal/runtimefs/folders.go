package runtimefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"kingdom/internal/securefs"
)

// errBlobMismatch is a stored blob whose bytes do not match its name.
var errBlobMismatch = errors.New("digest mismatch")

// blobReader reads canonical blobs through one pinned blob root for a whole
// operation, instead of opening the blob root for every file.
type blobReader struct {
	root *securefs.Root
}

func (s *Store) openBlobReader() (*blobReader, error) {
	root, err := securefs.OpenRoot(s.blobRoot)
	if err != nil {
		return nil, fmt.Errorf("open blob root: %w", err)
	}
	return &blobReader{root: root}, nil
}

func (b *blobReader) Close() error { return b.root.Close() }

// copy streams canonical bytes, verifying both stable identity and digest. The
// destination must remain staged until it succeeds.
func (b *blobReader) copy(ctx context.Context, blobID string, dst io.Writer) (int64, error) {
	trimmedBlobID := strings.TrimSpace(blobID)
	if trimmedBlobID == "" {
		return 0, fmt.Errorf("blob id is required")
	}
	if err := validateBlobID(trimmedBlobID); err != nil {
		return 0, err
	}
	relativePath := filepath.Join(trimmedBlobID[:2], trimmedBlobID[2:4], trimmedBlobID)
	identity, _, err := b.root.CopyRegular(ctx, relativePath, dst)
	if err != nil {
		return 0, fmt.Errorf("read blob %q: %w", trimmedBlobID, err)
	}
	if actual := identity.ContentSHA256; actual != trimmedBlobID {
		return 0, fmt.Errorf("read blob %q: %w (got %s)", trimmedBlobID, errBlobMismatch, actual)
	}
	return identity.SizeBytes, nil
}

// folderCursor hands out the pinned folders of entries visited in path order.
// It keeps the folders of the current path open, so entries that share a
// folder share its descriptor, and opens each folder below its pinned parent.
// What it holds is bounded by the depth of the tree, not by its size.
type folderCursor struct {
	root   *securefs.Root
	create bool
	names  []string
	dirs   []*securefs.Root
}

// newFolderCursor only opens folders that exist: what is missing is made by
// the write that needs it, after that write's bytes are verified.
func newFolderCursor(root *securefs.Root) *folderCursor {
	return &folderCursor{root: root}
}

// newCreatingFolderCursor makes the folders that are missing, for writes that
// have no bytes to verify first.
func newCreatingFolderCursor(root *securefs.Root) *folderCursor {
	return &folderCursor{root: root, create: true}
}

// folder returns the deepest pinned folder on the way to the slash-separated
// path, and the rest of the path below it.
func (c *folderCursor) folder(path string) (*securefs.Root, string) {
	components := strings.Split(path, "/")
	parents := components[:len(components)-1]
	keep := 0
	for keep < len(c.names) && keep < len(parents) && c.names[keep] == parents[keep] {
		keep++
	}
	c.closeFrom(keep)
	for _, component := range parents[keep:] {
		if c.create {
			if err := c.current().EnsureDir(component, 0o755); err != nil {
				break // The write below fails at the same place.
			}
		}
		dir, err := c.current().OpenDirRoot(component)
		if err != nil {
			break // Missing or not a folder: the write below replaces or makes it.
		}
		c.names = append(c.names, component)
		c.dirs = append(c.dirs, dir)
	}
	return c.current(), strings.Join(components[len(c.names):], "/")
}

func (c *folderCursor) current() *securefs.Root {
	if len(c.dirs) == 0 {
		return c.root
	}
	return c.dirs[len(c.dirs)-1]
}

func (c *folderCursor) closeFrom(n int) {
	for i := len(c.dirs) - 1; i >= n; i-- {
		_ = c.dirs[i].Close()
	}
	c.names, c.dirs = c.names[:n], c.dirs[:n]
}

func (c *folderCursor) Close() { c.closeFrom(0) }
