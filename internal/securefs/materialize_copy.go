package securefs

import (
	"context"
	"fmt"
	"io"
	"io/fs"
)

// ReplaceRegularCopy durably copies the regular file observed by no-follow
// enumeration, by cloning it or copying its bytes (see copyRegular). A source
// that differs from expected, or changes while it is copied, is rejected
// before anything publishes. It computes no content digest: use CopyRegular
// when the caller must verify canonical content.
func (r *Root) ReplaceRegularCopy(ctx context.Context, path string, source *Root, sourcePath string, expected FileIdentity, dirMode fs.FileMode) error {
	return r.copyRegular(ctx, path, source, sourcePath, expected, dirMode, durable)
}

// MaterializeRegularCopy is ReplaceRegularCopy without durability syncs, for an
// independent private copy whose canonical content is stored elsewhere.
func (r *Root) MaterializeRegularCopy(ctx context.Context, path string, source *Root, sourcePath string, expected FileIdentity, dirMode fs.FileMode) error {
	return r.copyRegular(ctx, path, source, sourcePath, expected, dirMode, rebuildable)
}

// copyRegular makes the copy. On macOS it clones the file where it can. Else it
// copies the bytes with io.Copy between the two files, which Linux does with
// copy_file_range(2): the file system shares the data where it can, as Btrfs
// and XFS do, or copies it in the kernel. Cancellation is checked between
// files, not within one.
func (r *Root) copyRegular(ctx context.Context, path string, source *Root, sourcePath string, expected FileIdentity, dirMode fs.FileMode, level durability) error {
	if expected.ContentSHA256 != "" {
		return fmt.Errorf("source %q: a copy cannot verify a content digest", sourcePath)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if cloned, err := r.cloneRegular(ctx, path, source, sourcePath, expected, dirMode, level); cloned || err != nil {
		return err
	}
	file, err := source.OpenRegular(sourcePath)
	if err != nil {
		return err
	}
	defer file.Close()
	before, err := openedFileIdentity(file)
	if err != nil {
		return err
	}
	if before != expected {
		return fmt.Errorf("source %q: %w", sourcePath, ErrIdentityMismatch)
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	return replaceRootRegularFrom(ctx, r, path, func(dst io.Writer) error {
		n, err := copyFileData(dst, file)
		if err != nil {
			return fmt.Errorf("source %q: %w", sourcePath, err)
		}
		if err := checkPinned(file, before, n); err != nil {
			return fmt.Errorf("source %q: %w", sourcePath, err)
		}
		return ctx.Err()
	}, info.Mode().Perm(), dirMode, info.ModTime(), level)
}

// copyFileData is io.Copy, replaceable by tests that do not run in parallel.
// Given two files it reaches the kernel's own copy, which a wrapped reader or
// writer would hide.
var copyFileData = io.Copy
