package store

import (
	"context"
	"testing"

	"kingdom/internal/testutil/testdb"
)

// A run's folders stay while its preview is not proven stopped.
func TestRunGuardiansQuiescentWaitsForTheRunsPreview(t *testing.T) {
	db := testdb.Open(t)
	s := New(db)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO preview_service_instances(instance_id,run_id,guard_id,ownership_json,state_dir,started_at) VALUES('preview_1','run_1','guard_1','{}','/tmp/preview_1','2026-12-27T12:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	for runID, want := range map[string]bool{"run_1": false, "run_2": true} {
		if quiescent, err := s.RunGuardiansQuiescent(ctx, runID); err != nil || quiescent != want {
			t.Errorf("%s: quiescent %t, %v; want %t", runID, quiescent, err, want)
		}
	}
	if _, err := db.Exec(`UPDATE preview_service_instances SET quiescent_at='2026-12-27T12:01:00Z', quiescence_basis='guardian'`); err != nil {
		t.Fatal(err)
	}
	if quiescent, err := s.RunGuardiansQuiescent(ctx, "run_1"); err != nil || !quiescent {
		t.Fatalf("stopped preview: quiescent %t, %v", quiescent, err)
	}
}
