package opencode

// KingdomShellProtectedPaths identifies the installed runtime files that
// must stay out of managed shell workspaces and toolchain mounts.
func KingdomShellProtectedPaths(kingdomHome, database, config, credential string) []string {
	var protected []string
	for _, path := range []string{kingdomHome, config, credential} {
		if path != "" {
			protected = append(protected, path)
		}
	}
	if database != "" {
		protected = append(protected, database, database+"-wal", database+"-shm", database+"-journal")
	}
	return protected
}
