package testutil

import "testing"

// SkipSingleGoroutineUnderRace skips, under the race detector, a test that
// starts no goroutines of its own. Such a test has no races to find, and the
// detector makes the Go-translated SQLite engine many times slower.
func SkipSingleGoroutineUnderRace(t testing.TB) {
	t.Helper()
	if raceEnabled {
		t.Skip("starts no goroutines of its own, so the race detector only slows it")
	}
}
