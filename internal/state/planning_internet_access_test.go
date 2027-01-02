package state

import (
	"context"
	"testing"

	"kingdom/internal/testutil/testdb"
)

// A planning session starts with Full Internet Access and keeps a change.
func TestPlanningSessionKeepsItsInternetAccess(t *testing.T) {
	db := testdb.Open(t)
	store := NewPlanningStore(db)
	ctx := context.Background()
	at := "2027-01-02T10:00:00Z"
	if _, err := store.CreateSession(ctx, CreatePlanningSessionRequest{PlanningSessionID: "net", Title: "Net", TitleState: "custom", LifecycleState: PlanningSessionLifecycleStateActive, ConversationState: PlanningSessionConversationStateReady, ProjectRoot: "/project", ModelSelectionJSON: `{}`, CreatedAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	session, _, err := store.GetSession(ctx, "net")
	if err != nil || session.InternetAccess != "full" {
		t.Fatalf("a new session's internet access = %q, %v", session.InternetAccess, err)
	}
	limited := "limited"
	if err := store.UpdateSession(ctx, UpdatePlanningSessionRequest{PlanningSessionID: "net", InternetAccess: &limited, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if session, _, err = store.GetSession(ctx, "net"); err != nil || session.InternetAccess != "limited" {
		t.Fatalf("updated internet access = %q, %v", session.InternetAccess, err)
	}
	everything := "everything"
	if err := store.UpdateSession(ctx, UpdatePlanningSessionRequest{PlanningSessionID: "net", InternetAccess: &everything, UpdatedAt: at}); err == nil {
		t.Fatal("an unknown internet access was kept")
	}
}
