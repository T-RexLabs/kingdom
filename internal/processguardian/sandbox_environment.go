package processguardian

import (
	"runtime"
	"strings"
)

// ShellLocaleEnvironment is the only host environment inherited by a
// sandboxed shell. Backends set paths, directories and proxy variables from
// the effective containment policy.
func ShellLocaleEnvironment(inherited []string) []string {
	var environment []string
	for _, entry := range inherited {
		name, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		switch name {
		case "LANG", "LANGUAGE", "TERM", "LC_ALL", "LC_ADDRESS", "LC_COLLATE", "LC_CTYPE", "LC_IDENTIFICATION", "LC_MEASUREMENT", "LC_MESSAGES", "LC_MONETARY", "LC_NAME", "LC_NUMERIC", "LC_PAPER", "LC_TELEPHONE", "LC_TIME":
			environment = append(environment, name+"="+value)
		}
	}
	return environment
}
