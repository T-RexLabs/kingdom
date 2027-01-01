//go:build race

package testutil

import "time"

// HangTimeout and raceEnabled under the race detector: see norace.go.
const HangTimeout = 5 * time.Minute

const raceEnabled = true
