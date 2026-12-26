package state

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

// A showcase has exactly one owner and one name there, its versions never
// change, and a planning session's showcases go with the session.
func TestShowcasesMigrationOwnsVersionsByTheirToolCall(t *testing.T) {
	db := testdb.Empty(t)
	ctx := context.Background()
	if err := dbmigrations.ApplyAll(ctx, db, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	const now = "2026-12-26T12:00:00Z"
	seedPlanningBinding(t, db, now)
	digest := strings.Repeat("c", 64)
	grant := func(id string) string {
		return `INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,started,completed_at,created_at) VALUES('` + id + `','binding','message','` + id + `','showcase_publish','{}','` + digest + `',0,'completed',1,'` + now + `','` + now + `')`
	}
	version := func(showcase, number, grantID, html string) string {
		return `INSERT INTO showcase_versions(showcase_id,version,grant_id,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('` + showcase + `',` + number + `,'` + grantID + `','message','` + grantID + `','` + digest + `',` + strconv.Itoa(len(html)) + `,'` + now + `','` + html + `')`
	}
	for _, statement := range []string{
		grant("grant_1"), grant("grant_2"), grant("grant_3"),
		`INSERT INTO showcases(showcase_id,planning_session_id,title,created_at) VALUES('shc_1','session','Mockup','` + now + `')`,
		version("shc_1", "1", "grant_1", "<p>one</p>"),
		version("shc_1", "2", "grant_2", "<p>two</p>"),
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	for _, statement := range []string{
		`INSERT INTO showcases(showcase_id,planning_session_id,title,created_at) VALUES('shc_same','session','Mockup','` + now + `')`,
		`INSERT INTO showcases(showcase_id,title,created_at) VALUES('shc_none','Orphan','` + now + `')`,
		`INSERT INTO showcases(showcase_id,planning_session_id,title,created_at) VALUES('shc_blank','session','','` + now + `')`,
		version("shc_1", "3", "grant_1", "<p>again</p>"),       // a grant publishes once
		version("shc_1", "2", "grant_3", "<p>two</p>"),         // a version number once
		version("shc_1", "3", "grant_missing", "<p>three</p>"), // only an admitted call
		`INSERT INTO showcase_versions(showcase_id,version,grant_id,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('shc_1',3,'grant_2','message','call','` + digest + `',99,'` + now + `','<p>short</p>')`,
		`INSERT INTO showcase_versions(showcase_id,version,grant_id,role_id,message_id,call_id,sha256,size_bytes,created_at,html) VALUES('shc_1',3,'grant_2','builder','message','call','` + digest + `',3,'` + now + `','abc')`,
	} {
		if _, err := db.Exec(statement); err == nil {
			t.Fatalf("accepted: %s", statement)
		}
	}
	for _, statement := range []string{
		`UPDATE showcases SET title = 'Other' WHERE showcase_id = 'shc_1'`,
		`UPDATE showcase_versions SET html = '<p>new</p>' WHERE version = 1`,
	} {
		if _, err := db.Exec(statement); err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Fatalf("%s: %v, want it refused", statement, err)
		}
	}
	if _, err := db.Exec(`DELETE FROM planning_sessions WHERE planning_session_id = 'session'`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM showcases) + (SELECT count(*) FROM showcase_versions)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d showcase rows left after their session was deleted (%v)", left, err)
	}
}
