package opencode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"kingdom/internal/execution/providerrequest"
)

func TestSandboxPreflightRefusesShellCapableRequestBeforeProviderStartup(t *testing.T) {
	unavailable := errors.New("native shell sandbox unavailable")
	service := &Service{probeShell: func(context.Context) error { return unavailable }}
	_, err := service.Prepare(context.Background(), ExecuteRequest{
		AttemptID: "attempt", InvocationID: "invocation", Agent: "builder",
		System: "build", WorkspacePath: t.TempDir(),
	})
	if !errors.Is(err, unavailable) {
		t.Fatalf("expected native probe failure, got %v", err)
	}
}

func TestShellSandboxProtectsNestedRuntimePathsAndUsesPrivateScratch(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nestedGit := filepath.Join(workspace, "nested", ".git")
	if err := os.MkdirAll(nestedGit, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := commandSandboxConfig{}
	sandbox, err := cfg.prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{})
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.close(true)
	if !slices.Contains(sandbox.spec.ProtectedPaths, nestedGit) ||
		!slices.Contains(sandbox.spec.ProtectedPaths, filepath.Join(workspace, ".kingdom")) {
		t.Fatalf("missing reserved paths: %v", sandbox.spec.ProtectedPaths)
	}
	if pathWithin(workspace, sandbox.spec.ScratchDir) || sandbox.spec.ProxyURL != "" {
		t.Fatalf("unexpected scratch or proxy configuration: %+v", sandbox.spec)
	}
	if _, err := cfg.prepare(context.Background(), workspace, nestedGit, providerrequest.CommandClaim{}); err == nil {
		t.Fatal("admitted a working directory inside protected Git state")
	}
	sandbox.close(true)
	if _, err := os.Stat(sandbox.spec.ScratchDir); !os.IsNotExist(err) {
		t.Fatalf("private scratch stayed after quiescence: %v", err)
	}
}
