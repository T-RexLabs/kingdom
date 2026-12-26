package processguardian

// CheckToolchainRoot reports whether the sandbox can share folder read-only.
// Bubblewrap refuses a folder with another mount inside it.
func CheckToolchainRoot(folder string) error {
	canonical, err := canonicalLinuxDirectory(folder)
	if err != nil {
		return err
	}
	return verifyLinuxReadMount(canonical, nil)
}
