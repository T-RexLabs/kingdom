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
	call := NativeCall{Identity: b.Identity, MessageID: "assistant", CallID: "command", Tool: "shell", Input: json.RawMessage(`{"command":"pwd","role":"forged-role","node_class":"validation_gates"}`)}
	claim, err := authority.ClaimCommand(context.Background(), call)
	if err != nil || !claim.Execute || !slices.Equal(claim.Network.AllowedDomains, []string{"default.example", "registry.example"}) {
		t.Fatalf("claim = %#v, error = %v", claim, err)
	}
	replayed, err := authority.ClaimCommand(context.Background(), call)
	if err != nil || replayed.Execute || len(replayed.Network.AllowedDomains) != 0 || replayed.ID != claim.ID {
		t.Fatalf("replayed claim = %#v, error = %v", replayed, err)
	}
}

func TestCommandClaimWithoutCanonicalNetworkOwnerRollsBack(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now }).WithCommandNetworkPolicy(testCommandNetworkPolicy(t))
	call := NativeCall{Identity: b.Identity, MessageID: "assistant", CallID: "command", Tool: "shell", Input: json.RawMessage(`{"command":"pwd"}`)}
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
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return guard
}
