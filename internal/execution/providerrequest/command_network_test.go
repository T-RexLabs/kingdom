package providerrequest

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"kingdom/internal/netaccess"
)

func TestCommandClaimNetworkComesFromTheRunAndAllowedHosts(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	execSQL(t, db, `UPDATE workflow_runs SET internet_access='limited' WHERE run_id='run'`)
	execSQL(t, db, `INSERT INTO allowed_hosts(host,created_at) VALUES('localhost:3000',?),('wiki.internal',?)`, now.Format(time.RFC3339), now.Format(time.RFC3339))
	authority := NewAuthority(db, func() time.Time { return now }).WithKingdomPorts(47991)
	call := ToolCall{Identity: b.Identity, MessageID: "assistant", CallID: "command", Tool: "shell", Input: json.RawMessage(`{"command":"pwd","internet_access":"full"}`)}
	claim, err := authority.ClaimCommand(context.Background(), call)
	if err != nil || !claim.Execute {
		t.Fatalf("claim = %#v, error = %v", claim, err)
	}
	network := claim.Network
	if network.Level != netaccess.Limited || len(network.Allowed) != 2 || !slices.Equal(network.KingdomPorts, []int{47991}) {
		t.Fatalf("a command's network is its run's level, the Allowed Hosts and Kingdom's ports, never its input: %#v", network)
	}
	if !slices.Equal(network.LoopbackPorts(), []int{3000}) {
		t.Fatalf("loopback ports = %v", network.LoopbackPorts())
	}
	replayed, err := authority.ClaimCommand(context.Background(), call)
	if err != nil || replayed.Execute || replayed.Network.Level != "" || replayed.ID != claim.ID {
		t.Fatalf("a replayed claim runs nothing and gets no network: %#v, error = %v", replayed, err)
	}
}

// A request's level is its run's, read from the attempt before the
// invocation exists, or its planner chat's, read from the planner's turn.
func TestRequestInternetAccessComesFromItsRunOrPlannerChat(t *testing.T) {
	db, _, _ := fixture(t, OwnerRun)
	execSQL(t, db, `UPDATE attempt_executions SET state='queued',active_provider_invocation_id=NULL WHERE attempt_id='attempt'`)
	execSQL(t, db, `DELETE FROM provider_invocations WHERE provider_invocation_id='inv'`)
	authority := NewAuthority(db, nil)
	if level, err := authority.InternetAccess(t.Context(), "attempt"); err != nil || level != netaccess.Full {
		t.Fatalf("a Full run's request = %v, error = %v", level, err)
	}
	execSQL(t, db, `UPDATE workflow_runs SET internet_access='off' WHERE run_id='run'`)
	if level, err := authority.InternetAccess(t.Context(), "attempt"); err != nil || level != netaccess.Off {
		t.Fatalf("an Off run's request = %v, error = %v", level, err)
	}
	if _, err := authority.InternetAccess(t.Context(), "unknown"); err == nil {
		t.Fatal("a level was inferred without a canonical attempt or planner turn")
	}

	planning, _, _ := fixture(t, OwnerPlanning)
	execSQL(t, planning, `UPDATE planning_sessions SET internet_access='limited' WHERE planning_session_id='plan'`)
	if level, err := NewAuthority(planning, nil).InternetAccess(t.Context(), "operation"); err != nil || level != netaccess.Limited {
		t.Fatalf("a Limited planner chat's request = %v, error = %v", level, err)
	}
}

// A run's dependency install reaches what its commands reach, and the
// package registries when the run is Off.
func TestRunSetupNetworkFollowsTheRun(t *testing.T) {
	db, _, now := fixture(t, OwnerRun)
	execSQL(t, db, `INSERT INTO allowed_hosts(host,created_at) VALUES('registry.company.dev',?)`, now.Format(time.RFC3339))
	authority := NewAuthority(db, nil).WithKingdomPorts(47991)
	for _, tc := range []struct {
		level   string
		want    netaccess.Level
		allowed int
	}{
		{"full", netaccess.Full, 1},
		{"limited", netaccess.Limited, 1},
		{"off", netaccess.Limited, 0},
	} {
		execSQL(t, db, `UPDATE workflow_runs SET internet_access=? WHERE run_id='run'`, tc.level)
		policy, err := authority.RunSetupNetwork(t.Context(), "run")
		if err != nil || policy.Level != tc.want || len(policy.Allowed) != tc.allowed || !slices.Equal(policy.KingdomPorts, []int{47991}) {
			t.Fatalf("%s run's setup network = %#v, %v", tc.level, policy, err)
		}
	}
	if _, err := authority.RunSetupNetwork(t.Context(), "unknown"); err == nil {
		t.Fatal("setup network without a run")
	}
}

func TestPlanningNetworkFollowsTheSession(t *testing.T) {
	db, _, now := fixture(t, OwnerPlanning)
	execSQL(t, db, `UPDATE planning_sessions SET internet_access='limited' WHERE planning_session_id='plan'`)
	execSQL(t, db, `INSERT INTO allowed_hosts(host,created_at) VALUES('docs.example.com',?)`, now.Format(time.RFC3339))
	policy, err := NewAuthority(db, nil).WithKingdomPorts(47991).PlanningNetwork(t.Context(), "plan")
	if err != nil || policy.Level != netaccess.Limited || len(policy.Allowed) != 1 || !slices.Equal(policy.KingdomPorts, []int{47991}) {
		t.Fatalf("planning network = %#v, %v", policy, err)
	}
	if _, err := NewAuthority(db, nil).PlanningNetwork(t.Context(), "unknown"); err == nil {
		t.Fatal("a network for no session")
	}
}
