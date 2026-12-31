//go:build !darwin && !linux

package browserinstall

import (
	"context"
	"errors"
	"os"
)

var errInUse = errors.New("the browser version is in use")

// lockRoot and lockInUse are never reached: no other platform has a pinned
// browser.
func lockRoot(context.Context, string) (func(), error) { return nil, ErrUnsupported }

func lockInUse(string, bool) (*os.File, error) { return nil, ErrUnsupported }
