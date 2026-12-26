//go:build !linux

package processguardian

// CheckToolchainRoot reports whether the sandbox can share folder read-only.
// Seatbelt and ProcessContainer can share any folder.
func CheckToolchainRoot(string) error { return nil }
