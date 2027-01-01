package state

import (
	"bytes"
	"context"
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/idempotency"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

// A new database's retention clock starts when it is created. Test databases
// start it at zero instead (testdb), so this is checked on a real migration.
func TestMigrationStartsRetentionClockWhenTheDatabaseIsCreated(t *testing.T) {
	t.Parallel()
	testutil.SkipSingleGoroutineUnderRace(t)

	db := testdb.Empty(t)
	before := time.Now().Unix()
	if err := dbmigrations.ApplyAll(context.Background(), db, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	after := time.Now().Unix()
	var highWater int64
	if err := db.QueryRow(`SELECT high_water_unix FROM idempotency_retention_clock WHERE singleton = 1`).Scan(&highWater); err != nil {
		t.Fatal(err)
	}
	if highWater < before || highWater > after {
		t.Fatalf("retention clock starts at %d, want between %d and %d", highWater, before, after)
	}
}

func TestIdempotencyStoreReserveFinalizeAndLookup(t *testing.T) {
	t.Parallel()

	db := testdb.Open(t)
	store := NewIdempotencyStore(db)
	now := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	rawKey, err := idempotency.GenerateWithReader("run-start", now, idempotency.DefaultTTL, bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	key, err := idempotency.Parse(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	record := IdempotencyRecord{
		ID:              "idem_a",
		Route:           "/runs",
		ActorID:         "actor_1",
		ClientKey:       rawKey,
		RequestHash:     "h_1",
		ResponseStatus:  201,
		ResponseHeaders: `{"Content-Type":"application/json"}`,
		ResponseBody:    `{"run_id":"run_1"}`,
		CreatedAt:       now.Format(time.RFC3339),
		UpdatedAt:       now.Format(time.RFC3339),
	}

	owner, _, err := store.ReserveVersioned(context.Background(), record, key, now)
	if err != nil || !owner {
		t.Fatalf("reserve idempotency record: owner=%v err=%v", owner, err)
	}
	if err := store.Finalize(context.Background(), record); err != nil {
		t.Fatalf("finalize idempotency record: %v", err)
	}

	got, found, err := store.Lookup(context.Background(), record.Route, record.ActorID, record.ClientKey)
	if err != nil {
		t.Fatalf("lookup idempotency record: %v", err)
	}
	if !found {
		t.Fatal("expected record to be found")
	}
	if got.RequestHash != record.RequestHash {
		t.Fatalf("request hash mismatch, got %q", got.RequestHash)
	}
	if got.ResponseStatus != record.ResponseStatus {
		t.Fatalf("response status mismatch, got %d", got.ResponseStatus)
	}
	if got.ResponseBody != record.ResponseBody {
		t.Fatalf("response body mismatch, got %s", got.ResponseBody)
	}
}

func TestIdempotencyStoreDuplicateScopeDoesNotTakeOwnership(t *testing.T) {
	t.Parallel()

	db := testdb.Open(t)
	store := NewIdempotencyStore(db)
	now := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	rawKey, err := idempotency.GenerateWithReader("run-start", now, idempotency.DefaultTTL, bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	key, err := idempotency.Parse(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	first := IdempotencyRecord{
		ID:              "idem_a",
		Route:           "/runs",
		ActorID:         "actor_1",
		ClientKey:       rawKey,
		RequestHash:     "h_1",
		ResponseStatus:  201,
		ResponseHeaders: `{"Content-Type":"application/json"}`,
		ResponseBody:    `{"run_id":"run_1"}`,
		CreatedAt:       now.Format(time.RFC3339),
		UpdatedAt:       now.Format(time.RFC3339),
	}
	second := first
	second.ID = "idem_b"
	second.RequestHash = "h_2"

	owner, _, err := store.ReserveVersioned(context.Background(), first, key, now)
	if err != nil || !owner {
		t.Fatalf("reserve first idempotency record: owner=%v err=%v", owner, err)
	}

	owner, _, err = store.ReserveVersioned(context.Background(), second, key, now)
	if err != nil {
		t.Fatal(err)
	}
	if owner {
		t.Fatal("duplicate scope took ownership")
	}
}

func TestIdempotencyStoreRetentionClockDoesNotMoveBackwardAndPrunesOnlyCompleted(t *testing.T) {
	t.Parallel()

	db := testdb.Open(t)
	store := NewIdempotencyStore(db)
	now := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	insert := func(id, status string, expiresAt time.Time) {
		t.Helper()
		_, err := db.Exec(`INSERT INTO idempotency_keys (
			idempotency_key_id, route, actor_id, client_key, request_hash, status,
			response_status, response_headers_json, response_body_json, created_at, updated_at, expires_at
		) VALUES (?, '/runs', 'actor_1', ?, ?, ?, 0, '{}', '{}', ?, ?, ?)`,
			id, id, id, status, now.Add(-2*time.Hour).Format(time.RFC3339), now.Add(-2*time.Hour).Format(time.RFC3339), expiresAt.Format(time.RFC3339))
		if err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("completed_expired", IdempotencyStatusCompleted, now.Add(-time.Minute))
	insert("pending_recent", IdempotencyStatusPending, now.Add(-30*time.Minute))
	insert("pending_abandoned", IdempotencyStatusPending, now.Add(-2*time.Hour))
	insert("completed_live", IdempotencyStatusCompleted, now.Add(time.Hour))

	rawKey, err := idempotency.GenerateWithReader("test", now, idempotency.DefaultTTL, bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	key, err := idempotency.Parse(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	clockRecord := IdempotencyRecord{
		ID: "clock", Route: "/clock", ActorID: "actor_1", ClientKey: rawKey,
		RequestHash: "clock", CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}
	owner, highWater, err := store.ReserveVersioned(context.Background(), clockRecord, key, now)
	if err != nil {
		t.Fatal(err)
	}
	if !owner {
		t.Fatal("first clock reservation was not owned")
	}
	if !highWater.Equal(now) {
		t.Fatalf("high water=%s want %s", highWater, now)
	}
	owner, highWater, err = store.ReserveVersioned(context.Background(), clockRecord, key, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if owner {
		t.Fatal("duplicate clock reservation was owned")
	}
	if !highWater.Equal(now) {
		t.Fatalf("clock moved backward to %s", highWater)
	}

	for id, wantFound := range map[string]bool{
		"completed_expired": false,
		"pending_recent":    true,
		"pending_abandoned": true,
		"completed_live":    true,
	} {
		_, found, err := store.Lookup(context.Background(), "/runs", "actor_1", id)
		if err != nil {
			t.Fatal(err)
		}
		if found != wantFound {
			t.Fatalf("%s found=%v want %v", id, found, wantFound)
		}
	}
}

func TestIdempotencyStoreExpiredPendingReservationStaysPending(t *testing.T) {
	t.Parallel()

	db := testdb.Open(t)

	store := NewIdempotencyStore(db)
	issuedAt := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	rawKey, err := idempotency.GenerateWithReader("test", issuedAt, idempotency.DefaultTTL, bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	key, err := idempotency.Parse(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	record := IdempotencyRecord{
		ID:          "pending_expired",
		Route:       "/mutations",
		ActorID:     "actor_1",
		ClientKey:   rawKey,
		RequestHash: "request_hash",
		CreatedAt:   issuedAt.Format(time.RFC3339),
		UpdatedAt:   issuedAt.Format(time.RFC3339),
	}
	owner, _, err := store.ReserveVersioned(context.Background(), record, key, issuedAt)
	if err != nil || !owner {
		t.Fatalf("reserve pending record: owner=%v err=%v", owner, err)
	}

	// An unresolved mutation stays pending however long after expiry the key is retried.
	now := key.ExpiresAt.Add(2 * time.Hour)
	owner, highWater, err := store.ReserveVersioned(context.Background(), record, key, now)
	if err != nil {
		t.Fatalf("reserve same expired key: %v", err)
	}
	if owner {
		t.Fatal("same-key retry took ownership of the unresolved mutation")
	}
	if !highWater.Equal(now) {
		t.Fatalf("high water=%s want %s", highWater, now)
	}

	got, found, err := store.Lookup(context.Background(), record.Route, record.ActorID, rawKey)
	if err != nil {
		t.Fatalf("lookup pending reservation: %v", err)
	}
	if !found || got.Status != IdempotencyStatusPending {
		t.Fatalf("pending reservation found=%v status=%q", found, got.Status)
	}
}
