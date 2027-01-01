package opencode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// noSessions is the ledger of a service that never created a session.
type noSessions struct{}

func (noSessions) RemovableSessions(context.Context) ([]string, error) { return nil, nil }
func (noSessions) MarkSessionsRemoved(context.Context, []string) error { return nil }

type recordingLedger struct {
	removable []string
	marked    []string
}

func (l *recordingLedger) RemovableSessions(context.Context) ([]string, error) {
	return l.removable, nil
}

func (l *recordingLedger) MarkSessionsRemoved(_ context.Context, ids []string) error {
	l.marked = append(l.marked, ids...)
	return nil
}

// sessionServer answers session deletions: 204 for held sessions, 404 for
// gone ones, and 500 for those listed in failing.
func sessionServer(t *testing.T, held, failing []string) (*Client, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var deleted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutPrefix(r.URL.Path, "/api/session/")
		if r.Method != http.MethodDelete || !ok {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case slices.Contains(failing, id):
			http.Error(w, "storage is in use", http.StatusInternalServerError)
		case slices.Contains(held, id) && !slices.Contains(deleted, id):
			deleted = append(deleted, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, `{"_tag":"SessionNotFoundError"}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	return client, &deleted
}

func sweepTarget(client *Client, tracked ...string) *serviceStart {
	sessions := map[string]*capturedSession{}
	for _, id := range tracked {
		sessions[id] = &capturedSession{}
	}
	return &serviceStart{client: client, capture: &capture{sessions: sessions, changed: make(chan struct{})}}
}

func TestRemoveSessionsDeletesWhatTheLedgerReleasesExceptTrackedSessions(t *testing.T) {
	t.Parallel()
	client, deleted := sessionServer(t, []string{"ses_done", "ses_kept"}, nil)
	ledger := &recordingLedger{removable: []string{"ses_done", "ses_kept", "ses_gone"}}
	if err := removeSessions(context.Background(), sweepTarget(client, "ses_kept"), ledger); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*deleted, []string{"ses_done"}) {
		t.Fatalf("deleted %v, want only the untracked held session", *deleted)
	}
	// A session OpenCode no longer holds counts as removed.
	if !slices.Equal(ledger.marked, []string{"ses_done", "ses_gone"}) {
		t.Fatalf("marked %v, want ses_done and ses_gone", ledger.marked)
	}
}

func TestRemoveSessionsKeepsARefusedSessionOwedAndRemovesTheRest(t *testing.T) {
	t.Parallel()
	client, _ := sessionServer(t, []string{"ses_a", "ses_c"}, []string{"ses_b"})
	ledger := &recordingLedger{removable: []string{"ses_a", "ses_b", "ses_c"}}
	err := removeSessions(context.Background(), sweepTarget(client), ledger)
	if serviceErr := (*ServiceError)(nil); !errors.As(err, &serviceErr) || serviceErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error = %v, want the refused deletion", err)
	}
	if !slices.Equal(ledger.marked, []string{"ses_a", "ses_c"}) {
		t.Fatalf("marked %v, want every session but the refused one", ledger.marked)
	}
}

func TestRemoveSessionsStopsWhenTheServerIsUnreachable(t *testing.T) {
	t.Parallel()
	client, err := NewClient("http://127.0.0.1:1", "secret")
	if err != nil {
		t.Fatal(err)
	}
	ledger := &recordingLedger{removable: []string{"ses_a", "ses_b"}}
	if err := removeSessions(context.Background(), sweepTarget(client), ledger); err == nil {
		t.Fatal("unreachable server reported no error")
	}
	if len(ledger.marked) != 0 {
		t.Fatalf("marked %v, want nothing", ledger.marked)
	}
}

func TestRemoveSessionsRecordsDeletionsInBatches(t *testing.T) {
	t.Parallel()
	var ids []string
	for i := range sessionRemovalBatch + 1 {
		ids = append(ids, fmt.Sprintf("ses_%03d", i))
	}
	client, _ := sessionServer(t, ids, nil)
	ledger := &countingLedger{removable: ids}
	if err := removeSessions(context.Background(), sweepTarget(client), ledger); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ledger.batches, []int{sessionRemovalBatch, 1}) {
		t.Fatalf("batches %v, want %d then 1", ledger.batches, sessionRemovalBatch)
	}
}

type countingLedger struct {
	removable []string
	batches   []int
}

func (l *countingLedger) RemovableSessions(context.Context) ([]string, error) {
	return l.removable, nil
}

func (l *countingLedger) MarkSessionsRemoved(_ context.Context, ids []string) error {
	if len(ids) > 0 {
		l.batches = append(l.batches, len(ids))
	}
	return nil
}
