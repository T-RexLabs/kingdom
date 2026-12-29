package providerrequest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"kingdom/internal/core/agenttools"
)

func showcaseCall(b Binding) ToolCall {
	return ToolCall{Identity: b.Identity, MessageID: "assistant", CallID: "publish", Tool: agenttools.ShowcasePublish, Input: json.RawMessage(`{"title":"Page","html":"<p>Hi</p>"}`)}
}

// toolMarks counts the rows a tool run left in a scratch table, standing in
// for the tool's own writes.
func toolMarks(t *testing.T, db *sql.DB) int {
	t.Helper()
	var marks int
	if err := db.QueryRow(`SELECT count(*) FROM tool_marks`).Scan(&marks); err != nil {
		t.Fatal(err)
	}
	return marks
}

func receiptOf(t *testing.T, db *sql.DB, callID string) string {
	t.Helper()
	var outcome sql.NullString
	var started sql.NullBool
	if err := db.QueryRow(`SELECT outcome,started FROM provider_tool_grants WHERE call_id=?`, callID).Scan(&outcome, &started); err != nil {
		t.Fatal(err)
	}
	if !outcome.Valid {
		return "pending"
	}
	if !started.Bool {
		return outcome.String + " unstarted"
	}
	return outcome.String
}

// A tool Kingdom runs is admitted, run and receipted in one transaction, so
// its grant never waits for a receipt and a replay finds what it did.
func TestRunToolAdmitsRunsAndReceiptsInOneTransaction(t *testing.T) {
	for _, kind := range []OwnerKind{OwnerRun, OwnerPlanning} {
		t.Run(string(kind), func(t *testing.T) {
			db, b, now := fixture(t, kind)
			bind(t, db, b, now)
			dispatch(t, db, b, now)
			execSQL(t, db, `CREATE TABLE tool_marks(grant_id TEXT)`)
			ctx := context.Background()
			authority := NewAuthority(db, func() time.Time { return now })
			mark := func(ctx context.Context, tx *sql.Tx, run ToolRun) error {
				if run.Replay {
					return nil
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO tool_marks VALUES(?)`, run.Grant.ID)
				return err
			}
			var seen ToolRun
			if err := authority.RunTool(ctx, showcaseCall(b), func(ctx context.Context, tx *sql.Tx, run ToolRun) error {
				seen = run
				return mark(ctx, tx, run)
			}); err != nil {
				t.Fatal(err)
			}
			if seen.Replay || !seen.Grant.Execute || !seen.Now.Equal(now) || seen.Owner.Kind != kind {
				t.Fatalf("run = %+v", seen)
			}
			if kind == OwnerRun && (seen.Owner.RunID != "run" || seen.Owner.AttemptID != "attempt" || seen.Owner.NodeRunID != "node" || seen.Owner.PlanningSessionID != "") {
				t.Fatalf("run owner = %+v", seen.Owner)
			}
			if kind == OwnerPlanning && (seen.Owner.PlanningSessionID != "plan" || seen.Owner.RunID != "" || seen.Owner.AttemptID != "") {
				t.Fatalf("planning owner = %+v", seen.Owner)
			}
			if got := receiptOf(t, db, "publish"); got != "completed" {
				t.Fatalf("receipt %s, want completed", got)
			}
			if toolMarks(t, db) != 1 {
				t.Fatal("the tool's writes were not committed with its grant")
			}

			var replay ToolRun
			if err := authority.RunTool(ctx, showcaseCall(b), func(ctx context.Context, tx *sql.Tx, run ToolRun) error {
				replay = run
				return mark(ctx, tx, run)
			}); err != nil {
				t.Fatal(err)
			}
			if !replay.Replay || replay.Grant.ID != seen.Grant.ID || toolMarks(t, db) != 1 {
				t.Fatalf("replay = %+v, marks %d", replay, toolMarks(t, db))
			}
			conflicting := showcaseCall(b)
			conflicting.Input = json.RawMessage(`{"title":"Other","html":"<p>Hi</p>"}`)
			if err := authority.RunTool(ctx, conflicting, mark); err == nil {
				t.Fatal("a call replayed with different input was run")
			}

			closeAdmission(t, db, b, now)
			if err := authority.CheckTerminal(ctx, b.Identity, terminalFor(t, b, "response", projectedTool(t, showcaseCall(b), "completed"))); err != nil {
				t.Fatalf("settlement does not match the published call: %v", err)
			}
			if err := RequireResourcesClosedTx(ctx, db, b.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A tool that fails leaves none of its writes, and its grant is receipted as
// failed so settlement still matches the call.
func TestRunToolRecordsAFailureWithoutTheToolsWrites(t *testing.T) {
	db, b, now := fixture(t, OwnerPlanning)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	execSQL(t, db, `CREATE TABLE tool_marks(grant_id TEXT)`)
	ctx := context.Background()
	authority := NewAuthority(db, func() time.Time { return now })
	refused := errors.New("the title is empty")
	err := authority.RunTool(ctx, showcaseCall(b), func(ctx context.Context, tx *sql.Tx, run ToolRun) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tool_marks VALUES(?)`, run.Grant.ID); err != nil {
			return err
		}
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the tool's failure", err)
	}
	if got := receiptOf(t, db, "publish"); got != "failed" {
		t.Fatalf("receipt %s, want failed", got)
	}
	if toolMarks(t, db) != 0 {
		t.Fatal("a failed tool's writes were kept")
	}
	var replayed bool
	if err := authority.RunTool(ctx, showcaseCall(b), func(ctx context.Context, tx *sql.Tx, run ToolRun) error {
		replayed = run.Replay
		return nil
	}); err != nil || !replayed {
		t.Fatalf("replay of a failed call: replay=%t err=%v", replayed, err)
	}
}

// Only tools Kingdom runs inside a transaction go through RunTool: OpenCode's
// own tools take a grant and report a receipt, and a command has a guardian.
func TestRunToolRefusesToolsItDoesNotRun(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now })
	for _, tool := range []string{"write", "read", agenttools.Shell, "unknown"} {
		call := showcaseCall(b)
		call.Tool, call.CallID = tool, "call-"+tool
		ran := false
		err := authority.RunTool(context.Background(), call, func(context.Context, *sql.Tx, ToolRun) error {
			ran = true
			return nil
		})
		if err == nil || ran {
			t.Fatalf("%s: ran=%t err=%v", tool, ran, err)
		}
	}
	var grants int
	if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("grants %d (%v), want none", grants, err)
	}
}

// A closed admission refuses a new call before the tool runs.
func TestRunToolRefusesAfterAdmissionCloses(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	closeAdmission(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now })
	ran := false
	if err := authority.RunTool(context.Background(), showcaseCall(b), func(context.Context, *sql.Tx, ToolRun) error {
		ran = true
		return nil
	}); err == nil || ran {
		t.Fatalf("ran=%t err=%v", ran, err)
	}
}

// A tool Kingdom runs is never granted for OpenCode to run: it would hold a
// grant with no receipt, and a later run of the call would find it taken.
func TestAdmitToolGrantsOnlyToolsOpenCodeRuns(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now })
	for _, tool := range agenttools.All() {
		call := showcaseCall(b)
		call.Tool, call.CallID = tool.Name, "call-"+tool.Name
		_, err := authority.AdmitTool(context.Background(), call)
		if (err == nil) != (tool.Runner == agenttools.OpenCode) {
			t.Fatalf("%s, run by %s: admitted=%t (%v)", tool.Name, tool.Runner, err == nil, err)
		}
	}
}

func pageCall(b Binding) ToolCall {
	return ToolCall{Identity: b.Identity, MessageID: "assistant", CallID: "open", Tool: agenttools.PageOpen, Input: json.RawMessage(`{"path":"/"}`)}
}

// A tool Kingdom runs outside the database, such as a page action, is
// granted durably before it runs, with its owner, and receipted after. A
// replay is never granted to run again. A grant left without its receipt,
// as by a crash during the action, owes nothing: such a tool changes no
// workspace.
func TestAdmitKingdomToolGrantsBeforeTheToolRuns(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	ctx := context.Background()
	authority := NewAuthority(db, func() time.Time { return now })
	grant, owner, err := authority.AdmitKingdomTool(ctx, pageCall(b))
	if err != nil || !grant.Execute || owner.Kind != OwnerRun || owner.RunID != "run" || owner.AttemptID != "attempt" {
		t.Fatalf("admit = %+v, %+v, %v", grant, owner, err)
	}
	if got := receiptOf(t, db, "open"); got != "pending" {
		t.Fatalf("receipt %s before the tool ended", got)
	}
	replay, _, err := authority.AdmitKingdomTool(ctx, pageCall(b))
	if err != nil || replay.Execute || replay.ID != grant.ID {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	closeAdmission(t, db, b, now)
	if err := RequireResourcesClosedTx(ctx, db, b.ID); err != nil {
		t.Fatalf("an unreceipted page call holds the request: %v", err)
	}
	started := true
	if err := authority.FinishTool(ctx, b.Identity, ToolReceipt{GrantID: grant.ID, Digest: grant.Digest, Outcome: "failed", Started: &started}); err != nil {
		t.Fatal(err)
	}
	if got := receiptOf(t, db, "open"); got != "failed" {
		t.Fatalf("receipt %s, want failed", got)
	}
	if err := authority.CheckTerminal(ctx, b.Identity, terminalFor(t, b, "response", projectedTool(t, pageCall(b), "error"))); err != nil {
		t.Fatalf("settlement does not match the page call: %v", err)
	}
}

// Only tools Kingdom runs outside the database and outside the workspace are
// admitted this way: OpenCode's own report receipts themselves, and a command
// has a guardian.
func TestAdmitKingdomToolRefusesOtherTools(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now })
	for _, tool := range []string{"write", "read", agenttools.Shell, "unknown"} {
		call := pageCall(b)
		call.Tool, call.CallID = tool, "call-"+tool
		if _, _, err := authority.AdmitKingdomTool(context.Background(), call); err == nil {
			t.Fatalf("%s was admitted", tool)
		}
	}
	closeAdmission(t, db, b, now)
	if _, _, err := authority.AdmitKingdomTool(context.Background(), pageCall(b)); err == nil {
		t.Fatal("a call was admitted after admission closed")
	}
}

// What a Kingdom tool call produced outside the database, such as a
// screenshot, is kept in the transaction that records its receipt, so it
// exists exactly when the call is receipted as completed.
func TestFinishKingdomToolKeepsTheCallsOutcomeWithItsReceipt(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	execSQL(t, db, `CREATE TABLE tool_marks(grant_id TEXT)`)
	ctx := context.Background()
	authority := NewAuthority(db, func() time.Time { return now })
	started := true
	mark := func(ctx context.Context, tx *sql.Tx, grantID string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tool_marks VALUES(?)`, grantID)
		return err
	}
	grant, _, err := authority.AdmitKingdomTool(ctx, pageCall(b))
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("the database is full")
	err = authority.FinishKingdomTool(ctx, b.Identity, ToolReceipt{GrantID: grant.ID, Digest: grant.Digest, Outcome: "completed", Started: &started}, func(ctx context.Context, tx *sql.Tx, _ time.Time) error {
		if err := mark(ctx, tx, grant.ID); err != nil {
			return err
		}
		return refused
	})
	if !errors.Is(err, refused) || receiptOf(t, db, "open") != "pending" || toolMarks(t, db) != 0 {
		t.Fatalf("a failed keep: err %v, receipt %s, marks %d", err, receiptOf(t, db, "open"), toolMarks(t, db))
	}
	if err := authority.FinishKingdomTool(ctx, b.Identity, ToolReceipt{GrantID: grant.ID, Digest: grant.Digest, Outcome: "completed", Started: &started}, func(ctx context.Context, tx *sql.Tx, at time.Time) error {
		if !at.Equal(now) {
			t.Errorf("keep ran at %v, want %v", at, now)
		}
		return mark(ctx, tx, grant.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if receiptOf(t, db, "open") != "completed" || toolMarks(t, db) != 1 {
		t.Fatalf("receipt %s, marks %d", receiptOf(t, db, "open"), toolMarks(t, db))
	}
}
