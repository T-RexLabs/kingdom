package state

import (
	"context"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

// Governance never runs a model, so its saved settings are deleted; the
// settings of roles that run a model are kept.
func TestGovernanceSettingsMigrationKeepsOnlyModelRoleSettings(t *testing.T) {
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	var before []dbmigrations.Migration
	for _, name := range names {
		if name >= "0014_drop_governance_agent_settings.up.sql" {
			break
		}
		raw, err := dbmigrations.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, dbmigrations.Migration{Name: name, SQL: raw})
	}
	if err := dbmigrations.Apply(ctx, db, before, at); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCanonicalRoles(ctx, db, at); err != nil {
		t.Fatal(err)
	}
	for _, roleID := range []string{"governance", "builder"} {
		if _, err := db.Exec(`INSERT INTO agent_role_configuration (role_id, guidance_override, voice_kind, voice_instruction, row_version, updated_at) VALUES (?, 'Saved guidance.', 'custom', 'Saved style.', 1, '2026-12-16T12:00:00Z')`, roleID); err != nil {
			t.Fatal(err)
		}
	}
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT role_id FROM agent_role_configuration ORDER BY role_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var kept []string
	for rows.Next() {
		var roleID string
		if err := rows.Scan(&roleID); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, roleID)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0] != "builder" {
		t.Fatalf("agent settings after migration = %v, want only builder", kept)
	}
	configuration, err := GetAgentConfiguration(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range configuration.Roles {
		if role.RoleID == "governance" || role.RoleID == "operator" {
			t.Errorf("roles without a model step must have no agent settings, got %s", role.RoleID)
		}
	}
}
