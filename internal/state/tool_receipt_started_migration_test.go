package state

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

// A receipt says whether its tool started. The rename keeps every receipt, and
// the table's checks and immutable receipts follow the new name.
func TestToolReceiptStartedMigrationKeepsEveryReceipt(t *testing.T) {
	testutil.SkipSingleGoroutineUnderRace(t)
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	applyMigrationsBefore(t, ctx, db, "0021_tool_receipt_started.up.sql", at)
	const now = "2026-12-26T12:00:00Z"
	seedPlanningBinding(t, db, now)
	digest := strings.Repeat("b", 64)
	for i, receipt := range []string{`NULL,NULL,NULL`, `'completed',1,'` + now + `'`, `'aborted',0,'` + now + `'`, `'failed',1,'` + now + `'`} {
		statement := fmt.Sprintf(`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,native_started,completed_at,created_at) VALUES('grant_%d','binding','message','call_%d','write','{}','%s',1,%s,'%s')`, i, i, digest, receipt, now)
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	before := grantRows(t, db, `SELECT grant_id,outcome,native_started,completed_at FROM provider_tool_grants ORDER BY grant_id`)
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if after := grantRows(t, db, `SELECT grant_id,outcome,started,completed_at FROM provider_tool_grants ORDER BY grant_id`); after != before {
		t.Fatalf("receipts changed in the migration:\nbefore %s\nafter  %s", before, after)
	}
	if _, err := db.Exec(`SELECT native_started FROM provider_tool_grants`); err == nil {
		t.Fatal("the old column is still there")
	}
	for _, statement := range []string{
		`UPDATE provider_tool_grants SET outcome = 'completed', started = 0, completed_at = '` + now + `' WHERE grant_id = 'grant_0'`,
		`UPDATE provider_tool_grants SET outcome = 'aborted', started = 1, completed_at = '` + now + `' WHERE grant_id = 'grant_0'`,
		`UPDATE provider_tool_grants SET outcome = 'completed', completed_at = '` + now + `' WHERE grant_id = 'grant_0'`,
	} {
		if _, err := db.Exec(statement); err == nil {
			t.Fatalf("accepted a receipt the checks refuse: %s", statement)
		}
	}
	_, err := db.Exec(`UPDATE provider_tool_grants SET started = 0 WHERE grant_id = 'grant_3'`)
	if err == nil || !strings.Contains(err.Error(), "tool receipt is immutable") {
		t.Fatalf("changed a recorded receipt: %v, want it refused", err)
	}
	if _, err := db.Exec(`UPDATE provider_tool_grants SET outcome = 'completed', started = 1, completed_at = ? WHERE grant_id = 'grant_0'`, now); err != nil {
		t.Fatalf("a pending grant can no longer take its receipt: %v", err)
	}
}
