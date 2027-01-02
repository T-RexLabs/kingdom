package planning

import (
	"testing"

	"kingdom/internal/state"
)

// A change writes only what it names: the chat's Internet Access alone never
// carries the model or title it read, which a model change made meanwhile
// would otherwise lose.
func TestSessionUpdateWritesOnlyTheNamedFields(t *testing.T) {
	session := state.PlanningSession{PlanningSessionID: "plan", Title: "Old", ModelSelectionJSON: `{"model":"stale"}`}
	limited := "limited"
	update, err := sessionUpdate(session, UpdateSessionInput{InternetAccess: &limited}, "now")
	if err != nil {
		t.Fatal(err)
	}
	if update.ModelSelectionJSON != nil || update.Title != nil || update.TitleState != nil || update.InternetAccess == nil || *update.InternetAccess != "limited" {
		t.Fatalf("an Internet Access change wrote %+v", update)
	}
	model := ` {"model":"new"} `
	update, err = sessionUpdate(session, UpdateSessionInput{ModelSelectionJSON: &model}, "now")
	if err != nil || update.ModelSelectionJSON == nil || *update.ModelSelectionJSON != `{"model":"new"}` || update.InternetAccess != nil {
		t.Fatalf("a model change wrote %+v, %v", update, err)
	}
	blank := "  "
	if _, err := sessionUpdate(session, UpdateSessionInput{Title: &blank}, "now"); err == nil {
		t.Fatal("a blank title was accepted")
	}
}
