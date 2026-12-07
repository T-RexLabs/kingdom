package opencode

import (
	"fmt"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

// openCodeGlobalPaths follows OpenCode's global-roots.ts and explicit config
// options using the environment and working directory of the service process.
func openCodeGlobalPaths(env []string, workDir string) ([]string, error) {
	value := func(name string) string {
		for i := len(env) - 1; i >= 0; i-- {
			entry := env[i]
			if len(entry) > len(name) && entry[len(name)] == '=' && serviceEnvNameMatches(entry[:len(name)], name) {
				return entry[len(name)+1:]
			}
		}
		return ""
	}
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	home := value(homeVariable)
	var paths []string
	for _, root := range []struct{ variable, fallback string }{
		{"XDG_CONFIG_HOME", ".config"},
		{"XDG_CACHE_HOME", ".cache"},
		{"XDG_DATA_HOME", ".local/share"},
		{"XDG_STATE_HOME", ".local/state"},
	} {
		base := value(root.variable)
		if base == "" {
			if home == "" {
				account, err := user.Current()
				if err != nil {
					return nil, fmt.Errorf("resolve OpenCode service account home: %w", err)
				}
				home = account.HomeDir
			}
			base = filepath.Join(home, filepath.FromSlash(root.fallback))
		}
		paths = append(paths, resolveOpenCodeServicePath(workDir, filepath.Join(base, "opencode"), value))
	}
	for _, name := range []string{"OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR"} {
		if override := value(name); override != "" {
			paths = append(paths, resolveOpenCodeServicePath(workDir, override, value))
		}
	}
	return paths, nil
}

func resolveOpenCodeServicePath(workDir, path string, envValue func(string) string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	if runtime.GOOS == "windows" {
		workingVolume, pathVolume := filepath.VolumeName(workDir), filepath.VolumeName(path)
		if pathVolume != "" {
			if !strings.EqualFold(workingVolume, pathVolume) {
				// Windows passes the current directory of another drive in a
				// hidden environment entry such as =D:=D:\current.
				workDir = envValue("=" + pathVolume)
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
