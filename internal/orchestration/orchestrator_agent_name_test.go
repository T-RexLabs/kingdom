package orchestration

import (
	"context"
	"testing"

	"kingdom/internal/testutil/testdb"
)

// An agent created for a role carries the role's own name, so a role whose
// name is not its ID title-cased, such as the UX Reviewer, reads right in
// the mailbox.
func TestAgentForRoleTakesTheRoleName(t *testing.T) {
	db := testdb.Open(t)
	mustExec(t, db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('ux-reviewer', 'UX Reviewer', 0, '2026-03-01T12:00:00Z')`)
	loop := orchestrationLoop{db: db}
	agentID, err := loop.ensureAgentForRole(context.Background(), "ux-reviewer", "2026-03-01T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRow(`SELECT display_name FROM agents WHERE agent_id = ?`, agentID).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "UX Reviewer" {
		t.Fatalf("agent name %q, want the role's name", name)
	}
}
