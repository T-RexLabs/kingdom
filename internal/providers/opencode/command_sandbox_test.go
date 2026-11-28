package opencode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
)

func TestSandboxPreflightRefusesShellCapableRequestBeforeProviderStartup(t *testing.T) {
	unavailable := errors.New("native shell sandbox unavailable")
	service := &Service{
		requests: &requestRuntime{authority: providerrequest.NewAuthority(nil, nil)},
		probeShell: func(_ context.Context, proxy bool) error {
			if proxy {
				t.Fatal("offline request required a proxy")
			}
			return unavailable
		},
	}
	_, err := service.Prepare(context.Background(), ExecuteRequest{
		AttemptID: "attempt", InvocationID: "invocation", Agent: "builder",
		System: "build", WorkspacePath: t.TempDir(),
	})
	if !errors.Is(err, unavailable) {
		t.Fatalf("expected native probe failure, got %v", err)
	}
}

func TestSandboxPreflightDoesNotApplyToPlanning(t *testing.T) {
	service := &Service{
		closed: true,
		probeShell: func(context.Context, bool) error {
			t.Fatal("read-only planning reached the shell probe")
			return nil
		},
	}
	_, err := service.Prepare(t.Context(), ExecuteRequest{
		AttemptID: "operation", InvocationID: "invocation", Agent: "plan-author",
		System: "plan", WorkspacePath: t.TempDir(),
	})
	if err == nil || err.Error() != "OpenCode service is closed" {
		t.Fatalf("planning did not proceed to service readiness: %v", err)
	}
}

func TestSandboxPreflightUsesApprovedDestinationsForCanonicalNode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		class    string
		wantMode bool
	}{
		{name: "offline class", class: workflow.NodeClassValidationGates},
		{name: "brokered class", class: workflow.NodeClassDelegatedExecution, wantMode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newOwnerFixture(t, t.TempDir())
			fixture.runOwner("attempt", "invocation")
			fixture.exec(`UPDATE attempt_executions SET state='queued',active_provider_invocation_id=NULL WHERE attempt_id='attempt'`)
			fixture.exec(`DELETE FROM provider_invocations WHERE provider_invocation_id='invocation'`)
			fixture.exec(`INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('correct','workflow','build-attempt','role',?,?)`, tc.class, fixture.now.Format(time.RFC3339Nano))
			policy, err := policyguard.NewGuard(policyguard.RolePolicy{Mode: "deny_by_default", ForbiddenCommandClasses: []string{"git_destructive"}}, policyguard.NetworkPolicy{
				Mode: "deny_by_default",
				Roles: map[string]policyguard.NetworkRoleRule{
					"role": {NodeClassOverrides: map[string][]string{workflow.NodeClassDelegatedExecution: {"registry.example"}}},
				},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			probeErr := errors.New("fixture capability probe returned")
			service := &Service{
				requests: &requestRuntime{authority: providerrequest.NewAuthority(fixture.db, nil).WithCommandNetworkPolicy(policy)},
				probeShell: func(_ context.Context, proxy bool) error {
					if proxy != tc.wantMode {
						t.Errorf("network probe mode = %t, want %t", proxy, tc.wantMode)
					}
					return probeErr
				},
			}
			_, err = service.Prepare(t.Context(), ExecuteRequest{
				AttemptID: "attempt", InvocationID: "invocation", Agent: "builder",
				System: "build", WorkspacePath: fixture.workspace,
			})
			if !errors.Is(err, probeErr) {
				t.Fatalf("returned %v before native preflight", err)
			}
		})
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
	defer sandbox.close(processguardian.Result{Quiescent: true})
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
	sandbox.close(processguardian.Result{Quiescent: true})
	if _, err := os.Stat(sandbox.spec.ScratchDir); !os.IsNotExist(err) {
		t.Fatalf("private scratch stayed after quiescence: %v", err)
	}
}
