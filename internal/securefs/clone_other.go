//go:build !darwin

package securefs

import "errors"

// CanCloneInto reports false: cloning is used only on macOS, where a byte copy
// of many small files is slow. Elsewhere copies are made byte by byte.
func (r *Root) CanCloneInto(dst *Root) bool { return false }

// CloneInto is not supported outside macOS, see CanCloneInto.
func (r *Root) CloneInto(name string, dst *Root) (FileIdentity, error) {
	return FileIdentity{}, errors.ErrUnsupported
}
