package testutil

import (
	"runtime/pprof"
	"strings"
	"sync"
)

var goroutineStacksPrinted sync.Once

// GoroutineStacks returns every goroutine's stack with its wait state and how
// long it has waited, so a test that gives up on a hang shows what is stuck.
// One hang can time out many parallel tests, so only the first caller in a
// test binary gets the stacks; later callers get a pointer to them.
func GoroutineStacks() string {
	stacks := "goroutine stacks were printed by an earlier failure in this test binary"
	goroutineStacksPrinted.Do(func() {
		var dump strings.Builder
		if err := pprof.Lookup("goroutine").WriteTo(&dump, 2); err != nil {
			stacks = "goroutine stacks unavailable: " + err.Error()
			return
		}
		stacks = dump.String()
	})
	return stacks
}
