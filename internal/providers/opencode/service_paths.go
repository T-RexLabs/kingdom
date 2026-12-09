package opencode

import (
	"fmt"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

// openCodeRoots are OpenCode's global roots, as global-roots.ts names them.
var openCodeRoots = []struct{ variable, fallback string }{
	{"XDG_CONFIG_HOME", ".config"},
	{"XDG_CACHE_HOME", ".cache"},
	{"XDG_DATA_HOME", ".local/share"},
	{"XDG_STATE_HOME", ".local/state"},
}

// openCodeGlobalPaths follows OpenCode's global-roots.ts and explicit config
// options using the environment and working directory of the service process.
func openCodeGlobalPaths(env []string, workDir string) ([]string, error) {
	var paths []string
	for _, root := range openCodeRoots {
		path, err := openCodeRoot(env, workDir, root.variable, root.fallback)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	for _, name := range []string{"OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR"} {
		if override := serviceEnvValue(env, name); override != "" {
			paths = append(paths, resolveOpenCodeServicePath(workDir, override, env))
		}
	}
	return paths, nil
}

// openCodeConfigDirectory is the global configuration folder OpenCode reads
// with this environment: OPENCODE_CONFIG_DIR replaces the XDG one.
func openCodeConfigDirectory(env []string, workDir string) (string, error) {
	if override := serviceEnvValue(env, "OPENCODE_CONFIG_DIR"); override != "" {
		return resolveOpenCodeServicePath(workDir, override, env), nil
	}
	return openCodeRoot(env, workDir, openCodeRoots[0].variable, openCodeRoots[0].fallback)
}

func openCodeRoot(env []string, workDir, variable, fallback string) (string, error) {
	base := serviceEnvValue(env, variable)
	if base == "" {
		homeVariable := "HOME"
		if runtime.GOOS == "windows" {
			homeVariable = "USERPROFILE"
		}
		home := serviceEnvValue(env, homeVariable)
		if home == "" {
			account, err := user.Current()
			if err != nil {
				return "", fmt.Errorf("resolve OpenCode service account home: %w", err)
			}
			home = account.HomeDir
		}
		base = filepath.Join(home, filepath.FromSlash(fallback))
	}
	return resolveOpenCodeServicePath(workDir, filepath.Join(base, "opencode"), env), nil
}

// serviceEnvValue is the value a process started with env sees for name.
func serviceEnvValue(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		entry := env[i]
		if len(entry) > len(name) && entry[len(name)] == '=' && serviceEnvNameMatches(entry[:len(name)], name) {
			return entry[len(name)+1:]
		}
	}
	return ""
}

func resolveOpenCodeServicePath(workDir, path string, env []string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	if runtime.GOOS == "windows" {
		workingVolume, pathVolume := filepath.VolumeName(workDir), filepath.VolumeName(path)
		if pathVolume != "" {
			if !strings.EqualFold(workingVolume, pathVolume) {
				// Windows passes the current directory of another drive in a
				// hidden environment entry such as =D:=D:\current.
				workDir = serviceEnvValue(env, "="+pathVolume)
				if !filepath.IsAbs(workDir) || !strings.EqualFold(filepath.VolumeName(workDir), pathVolume) {
					workDir = pathVolume + string(filepath.Separator)
				}
			}
			path = path[len(pathVolume):]
		}
		if path != "" && (path[0] == '\\' || path[0] == '/') {
			return filepath.Clean(workingVolume + path)
		}
	}
	return filepath.Join(workDir, path)
}
