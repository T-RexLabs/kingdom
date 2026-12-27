package guardedshell

import (
	"kingdom/internal/shelltools"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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
	cfg := SandboxConfig{tools: shelltools.Tools{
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

	cfg = SandboxConfig{toolchains: []string{root}}
	if _, err := cfg.shellAccess(workspace); err == nil || !strings.Contains(err.Error(), "shell toolchain overlaps the command workspace") {
		t.Fatalf("a configured folder overlapping the workspace must fail, got %v", err)
	}
}

func TestOpenCodeShellAccessGrantsToolchainsAndSeedsRunHomes(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, jdk, rust, removed := filepath.Join(root, "workspace"), filepath.Join(root, "jdk"), filepath.Join(root, "rust", "stable"), filepath.Join(root, "uninstalled")
	for _, directory := range []string{workspace, jdk, rust} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := SandboxConfig{languages: []shelltools.Toolchain{
		{Name: "Java", Status: shelltools.Available, Roots: []string{jdk}, Env: []string{"JAVA_HOME=" + jdk}},
		{Name: "Python", Status: shelltools.Available, Roots: []string{removed}, Env: []string{"UV_PYTHON_INSTALL_DIR=" + removed}},
		{Name: "Rust", Status: shelltools.Available, Roots: []string{rust}, Seed: []shelltools.SeedEntry{
			{Path: filepath.Join(".rustup", "toolchains", "stable"), Link: rust},
			{Path: filepath.Join(".rustup", "settings.toml"), Content: []byte("default_toolchain = \"stable\"\n")},
		}},
		{Name: "Inside", Status: shelltools.Available, Roots: []string{workspace}, Env: []string{"JAVA_HOME=" + workspace}},
	}}
	access, err := cfg.shellAccess(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{jdk, rust}; !slices.Equal(access.roots, want) {
		t.Errorf("roots = %v, want %v: a removed toolchain or one in the workspace is left out", access.roots, want)
	}
	if want := []string{"JAVA_HOME=" + jdk}; !slices.Equal(access.env, want) {
		t.Errorf("env = %v, want %v", access.env, want)
	}
	home := t.TempDir()
	if err := cfg.SeedRunHome(home); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(home, ".rustup", "toolchains", "stable")); err != nil || target != rust {
		t.Errorf("toolchain link = %q, %v", target, err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".rustup", "settings.toml")); err != nil || !strings.Contains(string(data), "stable") {
		t.Errorf("settings = %q, %v", data, err)
	}
}
