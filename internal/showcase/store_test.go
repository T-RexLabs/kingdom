package showcase

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/testutil/testdb"
)

var fixtureNow = time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

// fixture is a migrated database whose owners each have a bound, dispatched
// provider request.
type fixture struct {
	t         *testing.T
	db        *sql.DB
	authority *providerrequest.Authority
	store     *Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testdb.Open(t)
	authority := providerrequest.NewAuthority(db, func() time.Time { return fixtureNow })
	return &fixture{t: t, db: db, authority: authority, store: NewStore(db)}
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatalf("%v\n%s", err, query)
	}
}

// runRequest adds a running run, if needed, with a builder attempt whose
// request it binds and returns.
func (f *fixture) runRequest(run, attempt string) providerexecution.RequestIdentity {
	f.t.Helper()
	stamp := fixtureNow.Format(time.RFC3339Nano)
	expires := fixtureNow.Add(time.Hour).Format(time.RFC3339Nano)
	if f.db.QueryRow(`SELECT 1 FROM workflow_runs WHERE run_id=?`, run).Scan(new(int)) != nil {
		f.exec(`INSERT OR IGNORE INTO roles(role_id,display_name,can_spawn,created_at) VALUES('builder','Builder',0,?)`, stamp)
		f.exec(`INSERT OR IGNORE INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent','builder','busy',0,?,?)`, stamp, stamp)
		f.exec(`INSERT OR IGNORE INTO work_orders(work_order_id,work_order_title,work_order_text,metadata_json,created_at) VALUES('work','Work','Work','{}',?)`, stamp)
		f.exec(`INSERT OR IGNORE INTO workflow_definitions(workflow_definition_id,workflow_name,workflow_version,definition_json,created_at) VALUES('workflow','workflow','1','{}',?)`, stamp)
		f.exec(`INSERT INTO workflow_runs(run_id,work_order_id,workflow_definition_id,run_status,plan_state,created_at,updated_at) VALUES(?,'work','workflow','running','approved',?,?)`, run, stamp, stamp)
	}
	node, invocation := "node-"+attempt, "inv-"+attempt
	f.exec(`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES(?,?,?,1,1,'running','builder','agent')`, node, run, "build-"+attempt)
	f.exec(`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,lease_owner,lease_version,lease_expires_at,provider_session_id,created_at,updated_at) VALUES(?,?,?,'running','server_response','worker',1,?,?,?,?)`, attempt, run, node, expires, "session-"+attempt, stamp, stamp)
	f.exec(`INSERT INTO provider_invocations(provider_invocation_id,attempt_id,run_id,node_run_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES(?,?,?,?,'conversation',?,'open','server_response',?,?,?)`, invocation, attempt, run, node, "session-"+attempt, stamp, stamp, stamp)
	f.exec(`UPDATE attempt_executions SET active_provider_invocation_id=? WHERE attempt_id=?`, invocation, attempt)
	return f.bind(providerrequest.Owner{Kind: providerrequest.OwnerRun, InvocationID: invocation}, attempt)
}

// planningRequest adds a planning session with a running operation whose
// request it binds and returns.
func (f *fixture) planningRequest(session string) providerexecution.RequestIdentity {
	f.t.Helper()
	stamp := fixtureNow.Format(time.RFC3339Nano)
	expires := fixtureNow.Add(time.Hour).Format(time.RFC3339Nano)
	operation, invocation := "op-"+session, "inv-"+session
	f.exec(`INSERT INTO planning_sessions(planning_session_id,title,title_state,lifecycle_state,conversation_state,project_root,model_selection_json,created_at,updated_at) VALUES(?,'Plan','custom','active','processing','/project','{}',?,?)`, session, stamp, stamp)
	f.exec(`INSERT INTO planning_operations(operation_id,acp_run_id,planning_session_id,type,status,request_payload_json,lease_owner,lease_version,lease_expires_at,provider_session_id,created_at) VALUES(?,?,?,'reply','running','{}','worker',1,?,?,?)`, operation, "acp-"+session, session, expires, "session-"+session, stamp)
	f.exec(`INSERT INTO planning_provider_invocations(planning_provider_invocation_id,planning_operation_id,planning_session_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES(?,?,?,'conversation',?,'open','server_response',?,?,?)`, invocation, operation, session, "session-"+session, stamp, stamp, stamp)
	f.exec(`UPDATE planning_operations SET active_provider_invocation_id=? WHERE operation_id=?`, invocation, operation)
	f.exec(`UPDATE planning_sessions SET current_operation_id=? WHERE planning_session_id=?`, operation, session)
	return f.bind(providerrequest.Owner{Kind: providerrequest.OwnerPlanning, InvocationID: invocation}, session)
}

func (f *fixture) bind(owner providerrequest.Owner, key string) providerexecution.RequestIdentity {
	f.t.Helper()
	b := providerrequest.Binding{ID: "binding-" + key, Owner: owner, Identity: providerexecution.RequestIdentity{InstanceID: "instance", Generation: "generation", Location: "/project", SessionID: "session-" + key, ProfileID: "profile-" + key, RequestID: "request-" + key}, Lease: providerrequest.Lease{Owner: "worker", Version: 1}}
	tx, err := f.db.Begin()
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback()
	if err := providerrequest.BindTx(context.Background(), tx, b, fixtureNow); err != nil {
		f.t.Fatal(err)
	}
	if err := providerrequest.IssueDispatchTx(context.Background(), tx, b.ID, b.Identity, b.Lease, fixtureNow); err != nil {
		f.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
	return b.Identity
}

func publishCall(identity providerexecution.RequestIdentity, callID, title, html string) providerrequest.ToolCall {
	raw, _ := json.Marshal(map[string]string{"title": title, "html": html})
	return providerrequest.ToolCall{Identity: identity, MessageID: "message", CallID: callID, Tool: agenttools.ShowcasePublish, Input: raw}
}

func (f *fixture) publish(call providerrequest.ToolCall) (Version, error) {
	return Publish(context.Background(), f.authority, call)
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestPublishVersionsAShowcaseByItsTitle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	builder := f.runRequest("run", "attempt")
	first, err := f.publish(publishCall(builder, "call-1", "  Login flow ", "<p>one</p>"))
	if err != nil {
		t.Fatal(err)
	}
	if first.Number != 1 || first.Title != "Login flow" || first.Role != "builder" || first.AttemptID != "attempt" || first.SourceRunID != "" || first.MessageID != "message" || first.CallID != "call-1" || first.SizeBytes != len("<p>one</p>") || len(first.SHA256) != 64 {
		t.Fatalf("first version = %+v", first)
	}
	second, err := f.publish(publishCall(builder, "call-2", "Login flow", "<p>two</p>"))
	if err != nil {
		t.Fatal(err)
	}
	if second.ShowcaseID != first.ShowcaseID || second.Number != 2 || second.SHA256 == first.SHA256 {
		t.Fatalf("second version = %+v, first %+v", second, first)
	}
	other, err := f.publish(publishCall(builder, "call-3", "Dashboard", "<p>three</p>"))
	if err != nil || other.ShowcaseID == first.ShowcaseID || other.Number != 1 {
		t.Fatalf("another title = %+v, %v", other, err)
	}
	// A later step of the same run adds to the same showcase.
	reviser := f.runRequest("run", "attempt-2")
	third, err := f.publish(publishCall(reviser, "call-1", "Login flow", "<p>four</p>"))
	if err != nil || third.ShowcaseID != first.ShowcaseID || third.Number != 3 || third.AttemptID != "attempt-2" {
		t.Fatalf("a later step's version = %+v, %v", third, err)
	}
	// Another run and a planning session each have their own showcase.
	elsewhere, err := f.publish(publishCall(f.runRequest("run-2", "attempt-3"), "call-1", "Login flow", "<p>one</p>"))
	if err != nil || elsewhere.ShowcaseID == first.ShowcaseID || elsewhere.Number != 1 {
		t.Fatalf("another run's version = %+v, %v", elsewhere, err)
	}
	planned, err := f.publish(publishCall(f.planningRequest("session"), "call-1", "Login flow", "<p>one</p>"))
	if err != nil || planned.ShowcaseID == first.ShowcaseID || planned.Number != 1 || planned.Role != "" || planned.AttemptID != "" || planned.SourceRunID != "acp-session" {
		t.Fatalf("a planning session's version = %+v, %v", planned, err)
	}

	showcases, err := f.store.ForRun(ctx, "run")
	if err != nil {
		t.Fatal(err)
	}
	if len(showcases) != 2 || showcases[0].ID != first.ShowcaseID || showcases[1].ID != other.ShowcaseID {
		t.Fatalf("run showcases = %+v", showcases)
	}
	if versions := showcases[0].Versions; len(versions) != 3 || versions[0] != first || versions[1] != second || versions[2] != third {
		t.Fatalf("versions = %+v", versions)
	}
	if session, err := f.store.ForPlanningSession(ctx, "session"); err != nil || len(session) != 1 || session[0].Versions[0] != planned {
		t.Fatalf("planning showcases = %+v, %v", session, err)
	}
	if none, err := f.store.ForRun(ctx, "unknown"); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("unknown run's showcases = %#v, %v; want an empty list", none, err)
	}

	html, found, err := f.store.Content(ctx, first.ShowcaseID, second.SHA256)
	if err != nil || !found || html != "<p>two</p>" {
		t.Fatalf("content = %q, %t, %v", html, found, err)
	}
	if _, found, err := f.store.Content(ctx, other.ShowcaseID, second.SHA256); err != nil || found {
		t.Fatalf("another showcase's digest was served: %t, %v", found, err)
	}
}

func TestPublishReplayReturnsTheStoredVersion(t *testing.T) {
	f := newFixture(t)
	identity := f.planningRequest("session")
	call := publishCall(identity, "call", "Mockup", "<p>one</p>")
	first, err := f.publish(call)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.publish(call)
	if err != nil || replay != first {
		t.Fatalf("replay = %+v, %v; want %+v", replay, err, first)
	}
	if n := f.count(`SELECT count(*) FROM showcase_versions`); n != 1 {
		t.Fatalf("%d versions after a replay, want 1", n)
	}
	if _, err := f.publish(publishCall(identity, "call", "Mockup", "<p>changed</p>")); err == nil {
		t.Fatal("a replay with other input was accepted")
	}
}

func TestPublishRefusesInvalidInputAsAFailedCall(t *testing.T) {
	f := newFixture(t)
	identity := f.planningRequest("session")
	for name, call := range map[string]providerrequest.ToolCall{
		"empty title":   publishCall(identity, "c1", "   ", "<p>x</p>"),
		"long title":    publishCall(identity, "c2", strings.Repeat("é", MaxTitleRunes+1), "<p>x</p>"),
		"two lines":     publishCall(identity, "c3", "One\nTwo", "<p>x</p>"),
		"empty page":    publishCall(identity, "c4", "Page", " \n "),
		"page too big":  publishCall(identity, "c5", "Page", strings.Repeat("a", MaxHTMLBytes+1)),
		"unknown field": {Identity: identity, MessageID: "message", CallID: "c6", Tool: agenttools.ShowcasePublish, Input: json.RawMessage(`{"title":"Page","html":"<p>x</p>","css":""}`)},
		"missing html":  {Identity: identity, MessageID: "message", CallID: "c7", Tool: agenttools.ShowcasePublish, Input: json.RawMessage(`{"title":"Page"}`)},
	} {
		if _, err := f.publish(call); err == nil {
			t.Fatalf("%s was published", name)
		}
		if outcome := f.count(`SELECT count(*) FROM provider_tool_grants WHERE call_id=? AND outcome='failed' AND started=1`, call.CallID); outcome != 1 {
			t.Fatalf("%s: the call has no failed receipt", name)
		}
	}
	if n := f.count(`SELECT (SELECT count(*) FROM showcases) + (SELECT count(*) FROM showcase_versions)`); n != 0 {
		t.Fatalf("%d showcase rows after refused calls, want none", n)
	}
	if _, err := f.publish(publishCall(identity, "c8", strings.Repeat("é", MaxTitleRunes), strings.Repeat("a", MaxHTMLBytes))); err != nil {
		t.Fatalf("the largest allowed title and page were refused: %v", err)
	}
}

func TestDeletingAPlanningSessionRemovesItsShowcases(t *testing.T) {
	f := newFixture(t)
	if _, err := f.publish(publishCall(f.planningRequest("session"), "call", "Mockup", "<p>one</p>")); err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM planning_sessions WHERE planning_session_id='session'`)
	if n := f.count(`SELECT (SELECT count(*) FROM showcases) + (SELECT count(*) FROM showcase_versions)`); n != 0 {
		t.Fatalf("%d showcase rows left, want none", n)
	}
}

// A work order keeps the newest version of each of its planning session's
// showcases, even once the session is gone; each run starts with them, and
// the crew's next publish of a kept title is that showcase's next version.
func TestAWorkOrderKeepsItsPlanningShowcasesForItsRuns(t *testing.T) {
	f := newFixture(t)
	planner := f.planningRequest("session")
	for i, call := range []providerrequest.ToolCall{
		publishCall(planner, "call-1", "Mockup", "<p>first</p>"),
		publishCall(planner, "call-2", "Mockup", "<p>agreed</p>"),
		publishCall(planner, "call-3", "Flow", "<p>flow</p>"),
	} {
		if _, err := f.publish(call); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}
	builder := f.runRequest("run-1", "attempt-1")
	stamp := fixtureNow.Add(72 * time.Hour).Format(time.RFC3339Nano) // the run starts days after planning
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := KeepForWorkOrderTx(context.Background(), tx, "session", "work", stamp); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM planning_sessions WHERE planning_session_id='session'`)

	tx, err = f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := StartRunTx(context.Background(), tx, "work", "run-1", stamp); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	showcases, err := f.store.ForRun(context.Background(), "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(showcases) != 2 || showcases[0].Title != "Mockup" || showcases[1].Title != "Flow" {
		t.Fatalf("run showcases = %+v, want Mockup and Flow", showcases)
	}
	kept := showcases[0].Versions
	if len(kept) != 1 || kept[0].Number != 1 || !kept[0].FromPlanning || kept[0].Role != "" || kept[0].CallID != "call-2" {
		t.Fatalf("kept version = %+v, want version 1 of the agreed mockup, from planning", kept)
	}
	if kept[0].CreatedAt != fixtureNow.Format(time.RFC3339Nano) {
		t.Fatalf("kept version created at %s, want when the planner published it", kept[0].CreatedAt)
	}
	if html, ok, err := f.store.Content(context.Background(), kept[0].ShowcaseID, kept[0].SHA256); err != nil || !ok || html != "<p>agreed</p>" {
		t.Fatalf("kept content = %q %t %v", html, ok, err)
	}
	next, err := f.publish(publishCall(builder, "call-4", "Mockup", "<p>built</p>"))
	if err != nil {
		t.Fatal(err)
	}
	if next.ShowcaseID != kept[0].ShowcaseID || next.Number != 2 || next.FromPlanning {
		t.Fatalf("the crew's publish = %+v, want version 2 of the kept showcase", next)
	}
}
