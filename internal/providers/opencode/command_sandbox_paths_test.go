package opencode

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/shelltools"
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

func TestOpenCodeShellsSearchTheToolsOnKingdomsPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows shells use only the configured toolchain folders")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if runtime.GOOS == "linux" {
		// Discovery leaves out /tmp, where t.TempDir lives on Linux.
		root, err = os.MkdirTemp(".", ".shell-tools-")
		t.Cleanup(func() { _ = os.RemoveAll(root) })
		if err == nil {
			root, err = filepath.Abs(root)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	tools := filepath.Join(root, "opt", "node", "bin")
	configured := filepath.Join(root, "configured")
	project := filepath.Join(root, "project")
	for _, directory := range []string{home, tools, configured, filepath.Join(project, "bin")} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tools, "node"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(ServiceConfig{
		WorkDir:     project,
		RuntimeRoot: filepath.Join(root, "runtime"),
		Requests:    providerrequest.NewAuthority(nil, nil),
		Env: []string{
			"HOME=" + home,
			"PATH=" + strings.Join([]string{tools, filepath.Join(home, ".pyenv", "shims"), filepath.Join(project, "bin"), "/usr/bin"}, string(os.PathListSeparator)),
		},
		ShellToolchainRoots: []string{configured},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	workspace := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	roots, path, _, err := service.requests.commands.sandbox.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{configured, filepath.Dir(tools)}; !slices.Equal(roots, want) {
		t.Errorf("roots = %v, want the configured folder, then the PATH folder's install folder %v", roots, want)
	}
	if want := []string{filepath.Join(configured, "bin"), configured, tools, "/usr/bin"}; !slices.Equal(path, want) {
		t.Errorf("PATH = %v, want %v", path, want)
	}
}

func TestOpenCodeShellAccessLeavesOutOverlappingAndRemovedPathFolders(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(root, "workspace")
	inside := filepath.Join(workspace, "node_modules", ".bin")
	outside := filepath.Join(root, "tools", "bin")
	for _, directory := range []string{inside, outside} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	removed := filepath.Join(root, "uninstalled", "bin")
	cfg := commandSandboxConfig{tools: shelltools.Tools{
		Path:   []string{inside, removed, outside, "/usr/bin"},
		Roots:  []string{filepath.Dir(inside), removed, outside},
		Hidden: []string{filepath.Join(filepath.Dir(inside), "var"), filepath.Join(outside, "var")},
	}}
	roots, path, hidden, err := cfg.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{outside}; !slices.Equal(roots, want) {
		t.Errorf("roots = %v, want %v", roots, want)
	}
	if want := []string{outside, "/usr/bin"}; !slices.Equal(path, want) {
		t.Errorf("PATH = %v, want no folder inside the workspace, an overlapping root or a removed one: %v", path, want)
	}
	if want := []string{filepath.Join(outside, "var")}; !slices.Equal(hidden, want) {
		t.Errorf("hidden = %v, want only folders inside kept roots %v", hidden, want)
	}

	cfg = commandSandboxConfig{toolchains: []string{root}}
	if _, _, _, err := cfg.shellAccess(workspace); err == nil || !strings.Contains(err.Error(), "shell toolchain overlaps the command workspace") {
		t.Fatalf("a configured folder overlapping the workspace must fail, got %v", err)
	}
}

func TestOpenCodeRejectsProtectedPathOverRunHomes(t *testing.T) {
	homes, err := processguardian.RunHomesDirectory()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	_, err = NewService(ServiceConfig{
		WorkDir:             root,
		RuntimeRoot:         filepath.Join(root, "runtime"),
		Requests:            providerrequest.NewAuthority(nil, nil),
		ShellProtectedPaths: []string{filepath.Dir(homes)},
	})
	if err == nil || !strings.Contains(err.Error(), "shell homes") {
		t.Fatalf("a protected path over the run homes must be refused, got %v", err)
	}
}
