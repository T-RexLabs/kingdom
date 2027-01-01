package state

import (
	"context"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

func TestLinksMigrationKeepsSnapshotsAndPublicationRecords(t *testing.T) {
	testutil.SkipSingleGoroutineUnderRace(t)
	db := testdb.Empty(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	var before []dbmigrations.Migration
	for _, name := range names {
		if name >= "0009_links.up.sql" {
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
	for _, statement := range []string{
		`INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work', 'Old', 'Test', '{}', '2026-12-04T12:00:00Z')`,
		`INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('workflow', 'test', 'v1', '{}', '2026-12-04T12:00:00Z')`,
		`INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES ('run', NULL, 'work', 'workflow', 'running', 'approved', 1, '2026-12-04T12:00:00Z', '2026-12-04T12:00:00Z')`,
		`INSERT INTO agents (agent_id, role_id, status, spawn_depth, created_at, updated_at) VALUES ('agent', 'builder', 'idle', 0, '2026-12-04T12:00:00Z', '2026-12-04T12:00:00Z')`,
		`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version) VALUES ('node', 'run', 'implementation', 1, 1, 'succeeded', 'builder', 'agent', 1)`,
		`INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, completion_mode, created_at, updated_at) VALUES ('attempt', 'run', 'node', 'committed_success', 'server_response', '2026-12-04T12:00:00Z', '2026-12-04T12:00:00Z')`,
		`INSERT INTO filesystem_snapshots VALUES ('snapshot', 'run', NULL, 'baseline', '2026-12-04T12:00:00Z')`,
		`INSERT INTO filesystem_snapshot_entries VALUES ('snapshot', 'file.txt', 'file', 'blob', 4, 420, 7), ('snapshot', 'gone.txt', 'delete', '', 0, 0, 0)`,
		`INSERT INTO artifacts (artifact_id, run_id, node_run_id, attempt_id, artifact_kind, name, mime, path, sha256, size_bytes, mode_bits, producer_role, created_at) VALUES ('artifact', 'run', 'node', 'attempt', 'deliverable', 'file.txt', 'text/plain', 'file.txt', 'blob', 4, 420, 'builder', '2026-12-04T12:00:00Z')`,
		`INSERT INTO artifact_contents VALUES ('artifact', 'blob', 4, '2026-12-04T12:00:00Z')`,
		`INSERT INTO artifact_content_chunks VALUES ('artifact', 0, x'74657374')`,
		`INSERT INTO run_publication_batches (publication_batch_id, run_id, attempt_id, target_mode, status, created_at) VALUES ('batch', 'run', 'attempt', 'direct', 'failed', '2026-12-04T12:00:00Z')`,
		`INSERT INTO run_publication_entries (publication_entry_id, publication_batch_id, run_id, attempt_id, path, action, status, expected_sha256, observed_sha256, mode_bits, expected_mode_bits, observed_mode_bits, created_at) VALUES
			('changed', 'batch', 'run', 'attempt', 'file.txt', 'write', 'failed', 'old', 'old', 420, 420, 420, '2026-12-04T12:00:00Z'),
			('new', 'batch', 'run', 'attempt', 'new.txt', 'write', 'failed', '', '', 420, NULL, NULL, '2026-12-04T12:00:00Z'),
			('blocked', 'batch', 'run', 'attempt', 'blocked.txt', 'write', 'conflicted', '', '', 420, NULL, 0, '2026-12-04T12:00:00Z')`,
		`INSERT INTO run_publication_paths (run_id, path, artifact_action, blob_id, sha256, mode_bits, updated_at) VALUES ('run', 'file.txt', 'write', 'blob', 'blob', 420, '2026-12-04T12:00:00Z'), ('run', 'gone.txt', 'delete', '', '', NULL, '2026-12-04T12:00:00Z')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	if err := dbmigrations.ApplyAll(ctx, db, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		`SELECT group_concat(path || ':' || entry_type || ':' || blob_id || ':' || size_bytes || ':' || mode_bits || ':' || mtime_ns, ' ') FROM (SELECT * FROM filesystem_snapshot_entries ORDER BY path)`: "file.txt:file:blob:4:420:7 gone.txt:delete::0:0:0",
		`SELECT entry_type FROM artifacts`:                          "file",
		`SELECT CAST(content AS TEXT) FROM artifact_content_chunks`: "test",
		`SELECT group_concat(publication_entry_id || ':' || expected_entry_type || ':' || observed_entry_type, ' ') FROM (SELECT * FROM run_publication_entries ORDER BY publication_entry_id)`: "blocked::other changed:file:file new::",
		`SELECT group_concat(path || ':' || entry_type, ' ') FROM (SELECT * FROM run_publication_paths ORDER BY path)`:                                                                          "file.txt:file gone.txt:",
	} {
		var got string
		if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Errorf("%s\n got %q err=%v\nwant %q", query, got, err, want)
		}
	}
	if _, err := db.Exec(`INSERT INTO filesystem_snapshot_entries (snapshot_id, path, entry_type, blob_id) VALUES ('snapshot', 'link', 'link', 'blob')`); err != nil {
		t.Fatal(err)
	}
}
