//go:build !darwin

package securefs

import "testing"

// copyRoutes are the routes a copy can take here, each with a way to interrupt
// it during the copy: only the byte copy.
func copyRoutes() map[string]func(*testing.T, func()) {
	return map[string]func(*testing.T, func()){"bytes": interruptAfterCopyData}
}
