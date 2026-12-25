package state

import (
	"context"
	"strings"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

// Grants keep their receipts and say whether their tool could change the
// workspace. Tool names are left to Kingdom's tool registry, and a grant's
// identity, now with its workspace flag, stays immutable.
func TestToolGrantsMigrationRecordsWhetherEachGrantCanChangeTheWorkspace(t *testing.T) {
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	applyMigrationsBefore(t, ctx, db, "0018_provider_tool_grants.up.sql", at)
	const now = "2026-12-25T12:00:00Z"
	digest := strings.Repeat("a", 64)
	statements := []string{
		`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES('session','Plan','custom','active','processing','/project','{}','` + now + `','` + now + `')`,
		`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,lease_owner,lease_version,lease_expires_at,created_at) VALUES('operation','acp','session','reply','running','{}','worker',1,'` + now + `','` + now + `')`,
		`INSERT INTO planning_provider_invocations(planning_provider_invocation_id,planning_operation_id,planning_session_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('invocation','operation','session','conversation','provider-session','open','server_response','` + now + `','` + now + `','` + now + `')`,
		`INSERT INTO provider_requests(binding_id,planning_invocation_id,instance_id,generation,location,provider_session_id,profile_id,request_id,logical_session_id,lease_owner,lease_version,dispatch_issued_at,created_at) VALUES('binding','invocation','instance','generation','/project','provider-session','profile','request','conversation','worker',1,'` + now + `','` + now + `')`,
	}
	for i, tool := range []string{"write", "edit", "patch", "read", "glob", "grep"} {
		receipt := `NULL,NULL,NULL`
		if i%2 == 0 {
			receipt = `'completed',1,'` + now + `'`
		}
		statements = append(statements, `INSERT INTO provider_native_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,outcome,native_started,completed_at,created_at) VALUES('grant_`+tool+`','binding','message','call_`+tool+`','`+tool+`','{}','`+digest+`',`+receipt+`,'`+now+`')`)
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	var got string
	if err := db.QueryRow(`SELECT group_concat(tool || ':' || changes_workspace || ':' || COALESCE(outcome, 'pending'), ' ') FROM (SELECT * FROM provider_tool_grants ORDER BY created_at, grant_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "edit:1:pending glob:0:completed grep:0:pending patch:1:completed read:0:pending write:1:completed"; got != want {
		t.Fatalf("grants after the migration: %q, want %q", got, want)
	}
	if tableExists(t, db, "provider_native_grants") {
		t.Fatal("the old grants table is still there")
	}

	if _, err := db.Exec(`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at) VALUES('grant_new','binding','message','call_new','showcase_publish','{}','` + digest + `',0,'` + now + `')`); err != nil {
		t.Fatalf("a tool the registry may add is refused by the table: %v", err)
	}
	for _, statement := range []string{
		`UPDATE provider_tool_grants SET changes_workspace = 0 WHERE grant_id = 'grant_write'`,
		`UPDATE provider_tool_grants SET tool = 'read' WHERE grant_id = 'grant_write'`,
		`UPDATE provider_tool_grants SET outcome = 'failed' WHERE grant_id = 'grant_patch'`,
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at) VALUES('grant_flag','binding','message','call_flag','write','{}','` + digest + `',2,'` + now + `')`,
		`INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at) VALUES('grant_copy','binding','message','call_write','write','{}','` + digest + `',1,'` + now + `')`,
	} {
		if _, err := db.Exec(statement); err == nil {
			t.Fatalf("accepted after the migration: %s", statement)
		}
	}
	if _, err := db.Exec(`UPDATE provider_tool_grants SET outcome = 'completed', native_started = 1, completed_at = ? WHERE grant_id = 'grant_edit'`, now); err != nil {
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
