package opencode

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/shelltools"
)

func TestShellSandboxTrustOverlapUsesFilesystemIdentity(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
			_, err := NewService(ServiceConfig{RunHomesRoot: testRunHomesRoot(t),
				WorkDir:             root,
				RuntimeRoot:         filepath.Join(root, "runtime"),
				Requests:            providerrequest.NewAuthority(nil, nil),
				Sessions:            noSessions{},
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	service, err := NewService(ServiceConfig{RunHomesRoot: testRunHomesRoot(t),
		WorkDir:     project,
		RuntimeRoot: filepath.Join(root, "runtime"),
		Requests:    providerrequest.NewAuthority(nil, nil),
		Sessions:    noSessions{},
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
	access, err := service.requests.commands.sandbox.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{configured, filepath.Dir(tools)}; !slices.Equal(access.roots, want) {
		t.Errorf("roots = %v, want the configured folder, then the PATH folder's install folder %v", access.roots, want)
	}
	if want := []string{filepath.Join(configured, "bin"), configured, tools, "/usr/bin"}; !slices.Equal(access.path, want) {
		t.Errorf("PATH = %v, want %v", access.path, want)
	}
}

func TestOpenCodeShellAccessLeavesOutOverlappingAndRemovedPathFolders(t *testing.T) {
	t.Parallel()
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
	access, err := cfg.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{outside}; !slices.Equal(access.roots, want) {
		t.Errorf("roots = %v, want %v", access.roots, want)
	}
	if want := []string{outside, "/usr/bin"}; !slices.Equal(access.path, want) {
		t.Errorf("PATH = %v, want no folder inside the workspace, an overlapping root or a removed one: %v", access.path, want)
	}
	if want := []string{filepath.Join(outside, "var")}; !slices.Equal(access.hidden, want) {
		t.Errorf("hidden = %v, want only folders inside kept roots %v", access.hidden, want)
	}

	cfg = commandSandboxConfig{toolchains: []string{root}}
	if _, err := cfg.shellAccess(workspace); err == nil || !strings.Contains(err.Error(), "shell toolchain overlaps the command workspace") {
		t.Fatalf("a configured folder overlapping the workspace must fail, got %v", err)
	}
}

func TestOpenCodeRejectsProtectedPathOverRunHomes(t *testing.T) {
	t.Parallel()
	homes := testRunHomesRoot(t)
	root := t.TempDir()
	_, err := NewService(ServiceConfig{RunHomesRoot: homes,
		WorkDir:             root,
		RuntimeRoot:         filepath.Join(root, "runtime"),
		Requests:            providerrequest.NewAuthority(nil, nil),
		Sessions:            noSessions{},
		ShellProtectedPaths: []string{filepath.Dir(homes)},
	})
	if err == nil || !strings.Contains(err.Error(), "shell homes") {
		t.Fatalf("a protected path over the run homes must be refused, got %v", err)
	}
}

func TestOpenCodeShellAccessGrantsToolchainsAndSeedsRunHomes(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, jdk, rust, removed := filepath.Join(root, "workspace"), filepath.Join(root, "jdk"), filepath.Join(root, "rust", "stable"), filepath.Join(root, "uninstalled")
	pnpm := filepath.Join(root, "corepack", "pnpm-10")
	for _, directory := range []string{workspace, jdk, rust, pnpm} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := commandSandboxConfig{languages: []shelltools.Toolchain{
		{Name: shelltools.Java, Status: shelltools.Available, Roots: []string{jdk}, Env: []string{"JAVA_HOME=" + jdk}},
		{Name: "Python (uv)", Status: shelltools.Available, Roots: []string{removed}, Env: []string{"UV_PYTHON_INSTALL_DIR=" + removed}},
		{Name: "Rust (rustup)", Status: shelltools.Available, Roots: []string{rust}, Seed: []shelltools.SeedEntry{
			{Path: filepath.Join(".rustup", "toolchains", "stable"), Link: rust},
			{Path: filepath.Join(".rustup", "settings.toml"), Content: []byte("default_toolchain = \"stable\"\n")},
		}},
		{Name: "pnpm and Yarn (corepack)", Status: shelltools.Available, Roots: []string{pnpm}, Seed: []shelltools.SeedEntry{
			{Path: filepath.Join(".cache", "node", "corepack", "v1", "pnpm", "10.0.0"), Link: pnpm},
			{Path: filepath.Join(".cache", "node", "corepack", "lastKnownGood.json"), Content: []byte(`{"pnpm":"10.0.0"}`)},
		}},
		{Name: "Inside", Status: shelltools.Available, Roots: []string{workspace}, Env: []string{"JAVA_HOME=" + workspace}},
	}}
	access, err := cfg.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{jdk, rust, pnpm}; !slices.Equal(access.roots, want) {
		t.Errorf("roots = %v, want %v: a removed toolchain or one in the workspace is left out", access.roots, want)
	}
	if want := []string{"JAVA_HOME=" + jdk}; !slices.Equal(access.env, want) {
		t.Errorf("env = %v, want %v", access.env, want)
	}
	home := t.TempDir()
	if err := cfg.seedRunHome(home); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(home, ".rustup", "toolchains", "stable")); err != nil || target != rust {
		t.Errorf("toolchain link = %q, %v", target, err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".rustup", "settings.toml")); err != nil || !strings.Contains(string(data), "stable") {
		t.Errorf("settings = %q, %v", data, err)
	}
	// Nested seeds get their folders, as corepack's versions do.
	if target, err := os.Readlink(filepath.Join(home, ".cache", "node", "corepack", "v1", "pnpm", "10.0.0")); err != nil || target != pnpm {
		t.Errorf("corepack link = %q, %v", target, err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".cache", "node", "corepack", "lastKnownGood.json")); err != nil || string(data) != `{"pnpm":"10.0.0"}` {
		t.Errorf("corepack defaults = %q, %v", data, err)
	}
}

// A version manager whose linked version was removed since Kingdom started
// is left out with its shims, so a command finds the next match on PATH
// instead of a shim it can't run.
func TestOpenCodeShellAccessDropsShimsWithTheirManager(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, pyenv, brew, version := filepath.Join(root, "workspace"), filepath.Join(root, "pyenv"), filepath.Join(root, "brew", "bin"), filepath.Join(root, "python-3.13")
	shims := filepath.Join(pyenv, "shims")
	for _, directory := range []string{workspace, shims, brew, version} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := commandSandboxConfig{
		tools: shelltools.Tools{Path: []string{shims, brew}, Roots: []string{shims, brew}},
		languages: []shelltools.Toolchain{{
			Name: "Python (pyenv)", Status: shelltools.Available, Roots: []string{pyenv, version},
			Env: []string{"PYENV_ROOT=" + pyenv}, PathFolders: []string{shims},
		}},
	}
	access, err := cfg.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(access.path, []string{shims, brew}) || !slices.Equal(access.env, []string{"PYENV_ROOT=" + pyenv}) {
		t.Fatalf("path %v, env %v: want the shims and the manager", access.path, access.env)
	}
	if err := os.Remove(version); err != nil {
		t.Fatal(err)
	}
	if access, err = cfg.shellAccess(workspace); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(access.path, []string{brew}) || len(access.env) != 0 || slices.Contains(access.roots, pyenv) {
		t.Errorf("path %v, env %v, roots %v: want the manager and its shims left out", access.path, access.env, access.roots)
	}
}
