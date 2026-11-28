package opencode

import (
	"os"
	"path/filepath"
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

func TestOpenCodeRejectsToolchainContainingTrustedConfiguration(t *testing.T) {
	root := t.TempDir()
	toolchain := filepath.Join(root, "tools")
	if err := os.Mkdir(toolchain, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := NewService(ServiceConfig{
		WorkDir:             root,
		RuntimeRoot:         filepath.Join(root, "runtime"),
		Requests:            providerrequest.NewAuthority(nil, nil),
		Env:                 []string{"OPENCODE_CONFIG=" + filepath.Join(toolchain, "opencode.json")},
		ShellToolchainRoots: []string{toolchain},
	})
	if err == nil || !strings.Contains(err.Error(), "shell toolchain overlaps a protected path") {
		t.Fatalf("toolchain must exclude trusted OpenCode configuration, got %v", err)
	}
}
