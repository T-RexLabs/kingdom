//go:build race

package testutil

import "time"

// HangTimeout under the race detector: see hang_timeout.go.
const HangTimeout = 5 * time.Minute
