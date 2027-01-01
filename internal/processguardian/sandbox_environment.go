package processguardian

import (
	"fmt"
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

// appendSandboxVariables adds a command's own variables to the environment
// its sandbox built. None may replace a variable the sandbox set. Windows
// names ignore case.
func appendSandboxVariables(environment, variables []string) ([]string, error) {
	key := func(name string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(name)
		}
		return name
	}
	set := make(map[string]bool, len(environment))
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		set[key(name)] = true
	}
	for _, entry := range variables {
		name, _, _ := strings.Cut(entry, "=")
		if set[key(name)] {
			return nil, fmt.Errorf("sandbox variable %s is set by the sandbox", name)
		}
		set[key(name)] = true
		environment = append(environment, entry)
	}
	return environment, nil
}

// noProxy keeps clients' loopback traffic off the proxy where the sandbox
// reaches allowed apps on this machine directly.
const noProxy = "localhost,127.0.0.1,::1"

// proxyEnvironment points a command's clients at its proxy, in both the
// upper- and lower-case names different tools read, for http:// and https://.
// Without direct loopback, as on Windows, allowed apps on this machine are
// reached through the proxy too.
func proxyEnvironment(proxyURL string, directLoopback bool) []string {
	env := []string{"HTTP_PROXY=" + proxyURL, "HTTPS_PROXY=" + proxyURL, "http_proxy=" + proxyURL, "https_proxy=" + proxyURL}
	if directLoopback {
		env = append(env, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	}
	return env
}

// sandboxVariableNames are the variables some sandbox sets for every command,
// by their upper-case names: search path, folders, proxy and the Windows
// system variables.
var sandboxVariableNames = map[string]bool{
	"PATH": true, "PWD": true, "GOFLAGS": true, "TMPDIR": true, "TMP": true, "TEMP": true, "HOME": true,
	"XDG_CACHE_HOME": true, "XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true, "XDG_RUNTIME_DIR": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true,
	"SYSTEMROOT": true, "WINDIR": true, "SYSTEMDRIVE": true, "COMSPEC": true, "PATHEXT": true,
	"USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true, "GIT_TERMINAL_PROMPT": true,
}

// SandboxSetsVariable reports whether a sandbox may set name itself, on any
// platform, so a command's own variable by that name would be refused at
// launch. Toolchain variables, such as JAVA_HOME, count too.
func SandboxSetsVariable(name string) bool {
	_, toolchain := toolchainVariables[name]
	return sandboxVariableNames[strings.ToUpper(name)] || toolchain
}
