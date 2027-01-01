package state

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

// Grants keep every recorded value and say whether their tool could change the
// workspace. Tool names are left to Kingdom's tool registry, and a grant's
// identity, now with its workspace flag, and its receipt stay immutable.
func TestToolGrantsMigrationRecordsWhetherEachGrantCanChangeTheWorkspace(t *testing.T) {
	testutil.SkipSingleGoroutineUnderRace(t)
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	applyMigrationsBefore(t, ctx, db, "0018_provider_tool_grants.up.sql", at)
	const now = "2026-12-25T12:00:00Z"
	seedPlanningBinding(t, db, now)
	// Every row differs in every column, and the receipts cover each shape.
	receipts := []string{`NULL,NULL,NULL`, `'completed',1,'2026-12-25T12:10:00Z'`, `'aborted',0,'2026-12-25T12:20:00Z'`, `'failed',1,'2026-12-25T12:30:00Z'`}
	for i, tool := range []string{"write", "edit", "patch", "read", "glob", "grep"} {
		statement := fmt.Sprintf(`INSERT INTO provider_native_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,outcome,native_started,completed_at,created_at) VALUES('grant_%s','binding','message_%d','call_%d','%s','{"path":"file_%d"}','%s',%s,'2026-12-25T12:0%d:00Z')`,
			tool, i, i, tool, i, strings.Repeat(fmt.Sprintf("%x", i+1), 64), receipts[i%len(receipts)], i)
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	const columns = `grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,outcome,native_started,completed_at,created_at`
	before := grantRows(t, db, `SELECT `+columns+` FROM provider_native_grants ORDER BY grant_id`)
	applyMigrationsBefore(t, ctx, db, "0021_tool_receipt_started.up.sql", at.Add(time.Second))
	if after := grantRows(t, db, `SELECT `+columns+` FROM provider_tool_grants ORDER BY grant_id`); after != before {
		t.Fatalf("grants changed in the migration:\nbefore %s\nafter  %s", before, after)
	}
	if got, want := grantRows(t, db, `SELECT tool,changes_workspace FROM provider_tool_grants ORDER BY grant_id`), "edit|1 glob|0 grep|0 patch|1 read|0 write|1"; got != want {
		t.Fatalf("workspace flags %q, want %q", got, want)
	}
	if tableExists(t, db, "provider_native_grants") {
		t.Fatal("the old grants table is still there")
	}

	digest := strings.Repeat("a", 64)
	if _, err := db.Exec(`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at) VALUES('grant_new','binding','message','call_new','not_a_file_tool','{}','` + digest + `',0,'` + now + `')`); err != nil {
		t.Fatalf("the table still checks tool names: %v", err)
	}
	for _, change := range []string{"grant_id = 'other'", "binding_id = 'other'", "message_id = 'other'", "call_id = 'other'", "tool = 'read'", "input_json = '{}'", "identity_digest = '" + digest + "'", "changes_workspace = 0", "created_at = 'other'"} {
		_, err := db.Exec(`UPDATE provider_tool_grants SET ` + change + ` WHERE grant_id = 'grant_write'`)
		if err == nil || !strings.Contains(err.Error(), "tool grant identity is immutable") {
			t.Fatalf("SET %s: %v, want the identity refused", change, err)
		}
	}
	_, err := db.Exec(`UPDATE provider_tool_grants SET outcome = 'failed' WHERE grant_id = 'grant_edit'`)
	if err == nil || !strings.Contains(err.Error(), "tool receipt is immutable") {
		t.Fatalf("changed receipt: %v, want it refused", err)
	}
	for _, statement := range []string{
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at) VALUES('grant_flag','binding','message','call_flag','write','{}','` + digest + `',2,'` + now + `')`,
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at) VALUES('grant_copy','binding','message_0','call_0','write','{}','` + digest + `',1,'` + now + `')`,
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,created_at) VALUES('grant_half','binding','message','call_half','write','{}','` + digest + `',1,'completed','` + now + `')`,
	} {
		if _, err := db.Exec(statement); err == nil {
			t.Fatalf("accepted after the migration: %s", statement)
		}
	}
	if _, err := db.Exec(`UPDATE provider_tool_grants SET outcome = 'completed', native_started = 1, completed_at = ? WHERE grant_id = 'grant_write'`, now); err != nil {
		t.Fatalf("a pending grant can no longer take its receipt: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM provider_requests WHERE binding_id = 'binding'`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("grants left after their request was deleted: %d %v", left, err)
	}
}

// grantRows returns every row of the query, its columns joined by "|".
func grantRows(t *testing.T, db *sql.DB, query string) string {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for rows.Next() {
		values := make([]sql.NullString, len(names))
		targets := make([]any, len(values))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		fields := make([]string, len(values))
		for i, value := range values {
			fields[i] = "NULL"
			if value.Valid {
				fields[i] = value.String
			}
		}
		lines = append(lines, strings.Join(fields, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, " ")
}

// seedPlanningBinding adds one planning session's provider request, binding
// "binding", for a migration test to hang grants on.
func seedPlanningBinding(t *testing.T, db *sql.DB, now string) {
	t.Helper()
	for _, statement := range []string{
		`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session','Plan','custom','active','processing','/project','{}','` + now + `','` + now + `')`,
		`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,lease_owner,lease_version,lease_expires_at,created_at) VALUES('operation','acp','session','reply','running','{}','worker',1,'` + now + `','` + now + `')`,
		`INSERT INTO planning_provider_invocations(planning_provider_invocation_id,planning_operation_id,planning_session_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('invocation','operation','session','conversation','provider-session','open','server_response','` + now + `','` + now + `','` + now + `')`,
		`INSERT INTO provider_requests(binding_id,planning_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding','invocation','instance','generation','/project','provider-session','profile','request','conversation','worker',1,'` + now + `','` + now + `')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
}
