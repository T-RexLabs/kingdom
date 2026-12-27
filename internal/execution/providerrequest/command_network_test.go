package providerrequest

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/workflow"
)

func TestCommandClaimNetworkComesFromCanonicalWorkflowOwner(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	execSQL(t, db, `INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('correct','workflow','build','role',?,?)`, workflow.NodeClassDelegatedExecution, now.Format(time.RFC3339Nano))
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	guard := testCommandNetworkPolicy(t)
	authority := NewAuthority(db, func() time.Time { return now }).WithCommandNetworkPolicy(guard)
	call := ToolCall{Identity: b.Identity, MessageID: "assistant", CallID: "command", Tool: "shell", Input: json.RawMessage(`{"command":"pwd","role":"forged-role","node_class":"validation_gates"}`)}
	claim, err := authority.ClaimCommand(context.Background(), call)
	if err != nil || !claim.Execute || !slices.Equal(claim.Network.AllowedDomains, []string{"default.example", "registry.example"}) {
		t.Fatalf("claim = %#v, error = %v", claim, err)
	}
	replayed, err := authority.ClaimCommand(context.Background(), call)
	if err != nil || replayed.Execute || len(replayed.Network.AllowedDomains) != 0 || replayed.ID != claim.ID {
		t.Fatalf("replayed claim = %#v, error = %v", replayed, err)
	}
}

func TestCommandPreflightUsesCanonicalAttemptBeforeInvocationActivation(t *testing.T) {
	db, _, now := fixture(t, OwnerRun)
	execSQL(t, db, `UPDATE attempt_executions SET state='queued',active_provider_invocation_id=NULL WHERE attempt_id='attempt'`)
	execSQL(t, db, `DELETE FROM provider_invocations WHERE provider_invocation_id='inv'`)
	execSQL(t, db, `INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('correct','workflow','build','role',?,?)`, workflow.NodeClassDelegatedExecution, now.Format(time.RFC3339Nano))
	offline := NewAuthority(db, nil)
	if proxy, err := offline.CommandRequiresProxy(t.Context(), "attempt"); err != nil || proxy {
		t.Fatalf("offline preflight mode = %v, error = %v", proxy, err)
	}
	configured := offline.WithCommandNetworkPolicy(testCommandNetworkPolicy(t))
	if proxy, err := configured.CommandRequiresProxy(t.Context(), "attempt"); err != nil || !proxy {
		t.Fatalf("brokered preflight mode = %v, error = %v", proxy, err)
	}
	if _, err := configured.CommandRequiresProxy(t.Context(), "unknown"); err == nil {
		t.Fatal("preflight inferred a network mode without a canonical attempt")
	}
}

func TestCommandClaimWithoutCanonicalNetworkOwnerRollsBack(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now }).WithCommandNetworkPolicy(testCommandNetworkPolicy(t))
	call := ToolCall{Identity: b.Identity, MessageID: "assistant", CallID: "command", Tool: "shell", Input: json.RawMessage(`{"command":"pwd"}`)}
	if _, err := authority.ClaimCommand(context.Background(), call); err == nil {
		t.Fatal("claim succeeded without a canonical workflow node")
	}
	var claims int
	if err := db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&claims); err != nil || claims != 0 {
		t.Fatalf("recorded %d claims after rejection: %v", claims, err)
	}
}

func testCommandNetworkPolicy(t *testing.T) *policyguard.Guard {
	t.Helper()
	guard, err := policyguard.NewGuard(policyguard.RolePolicy{Mode: "deny_by_default", ForbiddenCommandClasses: []string{"git_destructive"}}, policyguard.NetworkPolicy{
		Mode: "deny_by_default",
		Roles: map[string]policyguard.NetworkRoleRule{
			"role": {
				DefaultAllowedDomains: []string{"default.example"},
				NodeClassOverrides: map[string][]string{
					workflow.NodeClassDelegatedExecution: {"registry.example"},
					workflow.NodeClassValidationGates:    {"other-node.example"},
				},
			},
			"forged-role": {DefaultAllowedDomains: []string{"other-role.example"}},
			"other-role":  {NodeClassOverrides: map[string][]string{workflow.NodeClassDelegatedExecution: {"registry.example"}}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return guard
}

// A run's dependency install gets its building node's network, from the
// run's own workflow definition.
func TestRunSetupNetworkComesFromTheBuildingNode(t *testing.T) {
	db, _, now := fixture(t, OwnerRun)
	authority := NewAuthority(db, nil).WithCommandNetworkPolicy(testCommandNetworkPolicy(t))
	if scope, err := authority.RunSetupNetworkScope(t.Context(), "run"); err != nil || len(scope.AllowedDomains) != 0 {
		t.Fatalf("without a building node: %#v, %v", scope, err)
	}
	execSQL(t, db, `INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('a-review','workflow','a-review','role',?,?)`, workflow.NodeClassValidationGates, now.Format(time.RFC3339Nano))
	execSQL(t, db, `INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('build','workflow','build','role',?,?)`, workflow.NodeClassDelegatedExecution, now.Format(time.RFC3339Nano))
	scope, err := authority.RunSetupNetworkScope(t.Context(), "run")
	if err != nil || !slices.Equal(scope.AllowedDomains, []string{"default.example", "registry.example"}) {
		t.Fatalf("setup network %#v, %v", scope, err)
	}
	if scope, err := NewAuthority(db, nil).RunSetupNetworkScope(t.Context(), "run"); err != nil || len(scope.AllowedDomains) != 0 {
		t.Fatalf("without a network policy: %#v, %v", scope, err)
	}
	// With several building nodes, the install reaches only what all of
	// them may reach.
	execSQL(t, db, `INSERT INTO roles(role_id,display_name,can_spawn,created_at) VALUES('other-role','Other Role',0,?)`, now.Format(time.RFC3339Nano))
	execSQL(t, db, `INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('rebuild','workflow','rebuild','other-role',?,?)`, workflow.NodeClassDelegatedExecution, now.Format(time.RFC3339Nano))
	scope, err = authority.RunSetupNetworkScope(t.Context(), "run")
	if err != nil || !slices.Equal(scope.AllowedDomains, []string{"registry.example"}) {
		t.Fatalf("setup network over two building nodes %#v, %v", scope, err)
	}
}
