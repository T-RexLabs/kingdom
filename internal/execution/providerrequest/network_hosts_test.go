package providerrequest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kingdom/internal/netaccess"
)

func TestRecordNetworkRefusesARowTheTableDoesNot(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	err := transaction(t, db, func(tx *sql.Tx) error {
		return RecordNetworkTx(context.Background(), tx, b.ID, "m", "c", []netaccess.Visit{{Host: "", Port: 443, Outcome: netaccess.Reached, Requests: 1}})
	})
	if err == nil {
		t.Fatal("a host the table refuses was dropped without an error")
	}
}

func TestCompletedCommandKeepsItsNetworkVisits(t *testing.T) {
	db, b, now := fixture(t, OwnerRun)
	bind(t, db, b, now)
	dispatch(t, db, b, now)
	authority := NewAuthority(db, func() time.Time { return now })
	call := writeCall(b)
	call.Tool = "shell"
	call.Input = json.RawMessage(`{"command":"npm install"}`)
	claim, err := authority.ClaimCommand(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	stamp := now.Format(time.RFC3339Nano)
	execSQL(t, db, `INSERT INTO provider_process_guards(guard_id,provider_invocation_id,attempt_id,run_id,node_run_id,command_ordinal,lifecycle,platform,guardian_pid,child_pid,tree_id,quiescence_capability_hash,lease_owner,lease_version,started_at,acknowledged_at,quiescent_at,quiescence_evidence_sha256,created_at,updated_at) VALUES('guard','inv','attempt','run','node',1,'quiescent','unix_process_group',1,2,'tree',?,'worker',1,?,?,?, ?,?,?)`, strings.Repeat("a", 64), stamp, stamp, stamp, strings.Repeat("b", 64), stamp, stamp)
	visits := []netaccess.Visit{
		{Host: "registry.npmjs.org", Port: 443, Outcome: netaccess.Reached, Requests: 12},
		{Host: "api.example.com", Port: 443, Outcome: netaccess.Refused, Reason: "it isn't in Allowed Hosts", Entry: "api.example.com", Requests: 1},
	}
	if err := authority.CompleteCommand(context.Background(), call.Identity, claim.ID, claim.Digest, "guard", visits); err != nil {
		t.Fatal(err)
	}
	// A replay, even with other hosts, keeps the first completion's.
	replayed := append(visits, netaccess.Visit{Host: "later.example", Port: 443, Outcome: netaccess.Reached, Requests: 1})
	if err := authority.CompleteCommand(context.Background(), call.Identity, claim.ID, claim.Digest, "guard", replayed); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT host,port,outcome,reason,allow_entry,requests FROM network_hosts WHERE binding_id=? AND call_id=? ORDER BY host`, b.ID, call.CallID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []netaccess.Visit
	for rows.Next() {
		var visit netaccess.Visit
		var outcome string
		if err := rows.Scan(&visit.Host, &visit.Port, &outcome, &visit.Reason, &visit.Entry, &visit.Requests); err != nil {
			t.Fatal(err)
		}
		visit.Outcome = netaccess.Outcome(outcome)
		got = append(got, visit)
	}
	if len(got) != 2 || got[0] != visits[1] || got[1] != visits[0] {
		t.Fatalf("a completed command's visits, kept once = %+v", got)
	}
}
