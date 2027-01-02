package agentbrowser

import (
	"context"
	"testing"
	"time"

	"kingdom/internal/testutil/testdb"
)

// A browser's record keeps whether it is a run's or a planning session's,
// so recovery after a restart finds it under the same scope.
func TestInstancesKeepTheirScope(t *testing.T) {
	db := testdb.Open(t)
	now := time.Now()
	for _, record := range []instance{
		{id: "browser_run", scope: RunScope("run_1"), guardID: "guard_run", ownershipJSON: `{}`, stateDir: "/tmp/run"},
		{id: "browser_plan", scope: PlanningScope("session_1"), guardID: "guard_plan", ownershipJSON: `{}`, stateDir: "/tmp/plan"},
	} {
		if err := registerInstance(context.Background(), db, record, now); err != nil {
			t.Fatal(err)
		}
	}
	open, err := openInstances(context.Background(), db)
	if err != nil || len(open) != 2 || open[0].scope != PlanningScope("session_1") || open[1].scope != RunScope("run_1") {
		t.Fatalf("open instances = %+v, %v", open, err)
	}
	if err := registerInstance(context.Background(), db, instance{id: "browser_none", guardID: "guard_none", ownershipJSON: `{}`, stateDir: "/tmp/none"}, now); err == nil {
		t.Fatal("a browser of no scope was recorded")
	}
}
