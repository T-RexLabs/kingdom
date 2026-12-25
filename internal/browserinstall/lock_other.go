//go:build !darwin && !linux

package browserinstall

import "context"

// lockRoot is never reached: no other platform has a pinned browser.
func lockRoot(context.Context, string) (func(), error) { return nil, ErrUnsupported }
