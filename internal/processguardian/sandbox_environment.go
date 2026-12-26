package processguardian

import (
	"runtime"
	"slices"
	"strings"
)

// linuxSandboxTemporary is where a Linux command finds its request's temporary
// directory.
const linuxSandboxTemporary = "/run/kingdom-sandbox/tmp"

// SandboxTemporaryDirectory is how a sandboxed command finds the temporary
// directory in its scratch: the variable that names it and the path it sees.
func SandboxTemporaryDirectory(scratch string) (variable, path string) {
	switch runtime.GOOS {
	case "linux":
		return "$TMPDIR", linuxSandboxTemporary
	case "windows":
		return "%TEMP%", scratch
	default:
		return "$TMPDIR", scratch
	}
}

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

// SystemPath lists the folders every sandboxed command searches after the
// folders in its SandboxSpec.Path. The sandbox provides them without a grant.
// Windows adds its system directory itself.
func SystemPath() []string {
	switch runtime.GOOS {
	case "linux":
		return []string{"/usr/local/bin", "/usr/bin", "/bin", "/usr/local/sbin", "/usr/sbin", "/sbin"}
	case "darwin":
		return []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	default:
		return nil
	}
}

// sandboxPath is a command's search path: its own folders, then the system
// folders not already among them.
func sandboxPath(path []string) []string {
	result := slices.Clone(path)
	for _, folder := range SystemPath() {
		if !slices.Contains(result, folder) {
			result = append(result, folder)
		}
	}
	return result
}

// sandboxHomeFolders are the XDG folders a run's home provides, relative to
// it, with the variables that name them. Runtime folders must be private to
// the user; package managers such as pnpm keep their store locks there, so a
// run's commands share those locks.
var sandboxHomeFolders = []struct{ name, leaf string }{
	{"XDG_CACHE_HOME", ".cache"}, {"XDG_CONFIG_HOME", ".config"},
	{"XDG_DATA_HOME", ".local/share"}, {"XDG_STATE_HOME", ".local/state"},
	{"XDG_RUNTIME_DIR", ".runtime"},
}

// sandboxHomeEnvironment names a run's home and its XDG folders as a command
// sees them, under visible: the home's path inside the sandbox. The folders
// were created with the home, before any command could change it.
func sandboxHomeEnvironment(visible string) []string {
	env := []string{"HOME=" + visible}
	for _, folder := range sandboxHomeFolders {
		env = append(env, folder.name+"="+visible+"/"+folder.leaf)
	}
	return env
}
