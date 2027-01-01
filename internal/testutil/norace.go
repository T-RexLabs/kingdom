//go:build !race

package testutil

import "time"

// HangTimeout is how long a test waits for something that should happen before
// it gives up. It only exists to stop a test that hangs, so it is long enough
// for a busy machine. The race detector makes code several times slower, so
// race builds wait longer (race.go).
const HangTimeout = time.Minute

// raceEnabled reports a race build (race.go).
const raceEnabled = false
