//go:build !darwin

package securefs

import (
	"context"
	"errors"
	"io/fs"
)

// CanCloneInto reports false: cloning is used only on macOS, where a byte copy
// of many small files is slow. Elsewhere copies are made by the kernel's copy,
// which shares the data where the file system can, see copyRegular.
func (r *Root) CanCloneInto(dst *Root) bool { return false }

// CloneInto is not supported outside macOS, see CanCloneInto.
func (r *Root) CloneInto(name string, dst *Root) (FileIdentity, error) {
	return FileIdentity{}, errors.ErrUnsupported
}

// cloneRegular clones nothing outside macOS, see CanCloneInto.
func (r *Root) cloneRegular(context.Context, string, *Root, string, FileIdentity, fs.FileMode, durability) (bool, error) {
	return false, nil
}
