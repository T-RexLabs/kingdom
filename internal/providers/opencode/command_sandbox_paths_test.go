package opencode

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"kingdom/internal/execution/providerrequest"
)

func TestShellSandboxTrustOverlapUsesFilesystemIdentity(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "Workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "workspace")
	if _, err := os.Stat(alias); os.IsNotExist(err) {
		if err := os.Symlink(workspace, alias); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(alias, "config", "opencode.json")
	overlaps, err := sandboxPathsOverlap(workspace, config)
	if err != nil || !overlaps {
		t.Fatalf("trusted path alias must overlap its workspace, got %t, %v", overlaps, err)
	}
}

func TestOpenCodeRejectsToolchainContainingProtectedPaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  func(toolchain string) string
	}{
		{name: "trusted configuration", env: func(toolchain string) string {
			return "OPENCODE_CONFIG=" + filepath.Join(toolchain, "opencode.json")
		}},
		// Relative to the working directory, as the child resolves it.
		{name: "effective cache", env: func(string) string { return "XDG_CACHE_HOME=" + filepath.Join("tools", "cache") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			toolchain := filepath.Join(root, "tools")
			if err := os.Mkdir(toolchain, 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := NewService(ServiceConfig{
				WorkDir:             root,
				RuntimeRoot:         filepath.Join(root, "runtime"),
				Requests:            providerrequest.NewAuthority(nil, nil),
				Env:                 []string{tc.env(toolchain)},
				ShellToolchainRoots: []string{toolchain},
			})
			if err == nil || !strings.Contains(err.Error(), "shell toolchain overlaps a protected path") {
				t.Fatalf("toolchain must exclude the %s, got %v", tc.name, err)
			}
		})
	}
}

func TestOpenCodeGlobalPathsUseEffectiveChildHomeAndXDGDirectories(t *testing.T) {
	workDir := t.TempDir()
	home := t.TempDir()
	childHome := "HOME"
	if runtime.GOOS == "windows" {
		childHome = "UserProfile"
	}
	paths, err := openCodeGlobalPaths([]string{
		childHome + "=" + home,
		"XDG_CACHE_HOME=old-cache",
		"XDG_CACHE_HOME=custom-cache",
		"XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_DATA_HOME=",
		"OPENCODE_CONFIG=custom.jsonc",
		"OPENCODE_CONFIG_DIR=" + filepath.Join(home, "config-override"),
	}, workDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(home, ".config", "opencode"), filepath.Join(workDir, "custom-cache", "opencode"),
		filepath.Join(home, ".local", "share", "opencode"), filepath.Join(home, "state", "opencode"),
		filepath.Join(workDir, "custom.jsonc"), filepath.Join(home, "config-override"),
	}
	if !slices.Equal(paths, want) {
		t.Fatalf("global paths = %v, want %v", paths, want)
	}
}

func TestOpenCodeGlobalPathsUseWindowsDriveDirectories(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows path semantics")
	}
	paths, err := openCodeGlobalPaths([]string{
		`=D:=D:\current`, `XDG_CONFIG_HOME=D:config`, `XDG_CACHE_HOME=C:cache`, `XDG_DATA_HOME=\data`, `XDG_STATE_HOME=E:state`,
	}, `C:\work`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`D:\current\config\opencode`, `C:\work\cache\opencode`, `C:\data\opencode`, `E:\state\opencode`}
	if !slices.Equal(paths, want) {
		t.Fatalf("global paths = %v, want %v", paths, want)
	}
}
