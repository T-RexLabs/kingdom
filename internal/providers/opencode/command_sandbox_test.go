package opencode

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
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
		AttemptID: "attempt", InvocationID: "invocation", RunID: "run", Agent: "builder",
		System: "build", WorkspacePath: t.TempDir(),
	})
	if !errors.Is(err, unavailable) {
		t.Fatalf("expected native probe failure, got %v", err)
	}
	preflight, ok := errors.AsType[*providerrequest.SandboxPreflightError](err)
	if !ok || preflight.OperatorMessage == "" {
		t.Fatalf("expected an operator-facing sandbox explanation, got %v", err)
	}
}

func TestSandboxPreflightMessageExplainsNativeFailureWithoutRawDiagnostics(t *testing.T) {
	for _, tc := range []struct{ platform, cause, want string }{
		{"darwin", "process tracking was not verified: private_path", "find and stop every process"},
		{"darwin", "process tracking was not verified: processes kept exiting: private_path", "too busy"},
		{"darwin", "verify Seatbelt command broker: broker connection: private_path", "could not reach the local HTTPS broker"},
		{"linux", "bwrap: setting up uid map: Permission denied: private_path", "permits unprivileged user namespaces"},
		{"windows", "Windows ProcessContainer could not reach the packaged Kingdom HTTPS broker. Check the installed package and run InstallSandboxFirewall.ps1: private_path", "Run InstallSandboxFirewall.ps1"},
	} {
		message := sandboxPreflightMessage(tc.platform, true, errors.New(tc.cause))
		if !strings.Contains(message, tc.want) || strings.Contains(message, "private_path") {
			t.Errorf("sandbox message for %s = %q, want %q without raw detail", tc.platform, message, tc.want)
		}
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
				AttemptID: "attempt", InvocationID: "invocation", RunID: "run", Agent: "builder",
				System: "build", WorkspacePath: fixture.workspace,
			})
			if !errors.Is(err, probeErr) {
				t.Fatalf("returned %v before native preflight", err)
			}
		})
	}
}

func TestShellRequestMustBelongToARun(t *testing.T) {
	req := ExecuteRequest{AttemptID: "attempt", InvocationID: "invocation", WorkspacePath: t.TempDir(), System: "system", Agent: "qa-validator"}
	if err := requirePrepareRequest(req); err == nil || !strings.Contains(err.Error(), "run") {
		t.Fatalf("a shell request without a run was accepted: %v", err)
	}
	req.Agent = "reviewer"
	if err := requirePrepareRequest(req); err != nil {
		t.Fatalf("a request without the shell needs no run: %v", err)
	}
}
