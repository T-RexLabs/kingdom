package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type openItemSessionResponse struct {
	Session struct {
		ID             string `json:"planning_session_id"`
		OpenItemOrigin *struct {
			RunID    string `json:"run_id"`
			RunTitle string `json:"run_title"`
			Text     string `json:"text"`
		} `json:"open_item_origin"`
	} `json:"session"`
	OpeningMessage struct {
		Question struct {
			Prompt string `json:"prompt"`
		} `json:"question_payload"`
	} `json:"opening_message"`
}

func createOpenItemSession(t *testing.T, handler http.Handler, key string, openItem map[string]any) (int, openItemSessionResponse, string) {
	t.Helper()
	body := map[string]any{}
	if openItem != nil {
		body["open_item"] = openItem
	}
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodPost, path: "/api/v1/planning-sessions", idempotencyKey: key, body: body})
	var got openItemSessionResponse
	if res.Code == http.StatusCreated {
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}
	return res.Code, got, res.Body.String()
}

func runOpenItemSessions(t *testing.T, handler http.Handler, runID string) []string {
	t.Helper()
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/runs/" + runID})
	var got struct {
		OpenItems struct {
			Items []struct {
				PlanningSessionID string `json:"planning_session_id"`
			} `json:"items"`
		} `json:"open_items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got.OpenItems.Items))
	for _, item := range got.OpenItems.Items {
		ids = append(ids, item.PlanningSessionID)
	}
	return ids
}

func TestPlanningSessionFollowsUpARunOpenItem(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	seedSettledAnswer(t, db, runID, "plan_drafting", "plan_drafting", "plan-author", `{"open_items":["Approve lodging $200 per night.","Confirm the currency."]}`, "2026-04-30T12:01:00Z")

	code, created, body := createOpenItemSession(t, handler, "open-item-1", map[string]any{"run_id": runID, "text": "Confirm the currency."})
	if code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, body)
	}
	origin := created.Session.OpenItemOrigin
	if origin == nil || origin.RunID != runID || origin.RunTitle != "Seed work order" || origin.Text != "Confirm the currency." {
		t.Fatalf("origin = %+v", origin)
	}
	if created.OpeningMessage.Question.Prompt != "How would you like to follow up on this Open Item?" {
		t.Fatalf("opening question = %q", created.OpeningMessage.Question.Prompt)
	}

	detail := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/planning-sessions/" + created.Session.ID})
	if !strings.Contains(detail.Body.String(), `"open_item_origin":{"run_id":"`+runID+`","run_title":"Seed work order","text":"Confirm the currency."}`) {
		t.Fatalf("session detail lacks its origin: %s", detail.Body.String())
	}
	if got := runOpenItemSessions(t, handler, runID); got[0] != "" || got[1] != created.Session.ID {
		t.Fatalf("item sessions = %v", got)
	}

	// The latest session started from an item is the one the run offers.
	_, again, _ := createOpenItemSession(t, handler, "open-item-2", map[string]any{"run_id": runID, "text": "Confirm the currency."})
	if got := runOpenItemSessions(t, handler, runID); got[1] != again.Session.ID {
		t.Fatalf("item sessions after a second session = %v, want %s", got, again.Session.ID)
	}

	deleted := performJSONRequest(t, handler, requestSpec{method: http.MethodDelete, path: "/api/v1/planning-sessions/" + again.Session.ID, idempotencyKey: "open-item-delete"})
	if deleted.Code >= 300 {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	if got := runOpenItemSessions(t, handler, runID); got[1] != created.Session.ID {
		t.Fatalf("item sessions after deleting the latest = %v, want %s", got, created.Session.ID)
	}
}

func TestPlanningSessionRefusesTextThatIsNotARunOpenItem(t *testing.T) {
	handler, db := newAPIServerForTest(t)
	runID := seedRunViaAPI(t, handler)
	seedSettledAnswer(t, db, runID, "plan_drafting", "plan_drafting", "plan-author", `{"open_items":["Confirm the currency."]}`, "2026-04-30T12:01:00Z")

	if code, _, body := createOpenItemSession(t, handler, "not-an-item", map[string]any{"run_id": runID, "text": "Confirm the currency"}); code != http.StatusBadRequest {
		t.Fatalf("near match = %d %s", code, body)
	}
	if code, _, body := createOpenItemSession(t, handler, "unknown-run", map[string]any{"run_id": "run-missing", "text": "Confirm the currency."}); code != http.StatusNotFound {
		t.Fatalf("unknown run = %d %s", code, body)
	}
	var sessions int
	if err := db.QueryRow(`SELECT COUNT(*) FROM planning_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("refused requests created %d sessions (%v)", sessions, err)
	}

	code, plain, body := createOpenItemSession(t, handler, "plain", nil)
	if code != http.StatusCreated || plain.Session.OpenItemOrigin != nil || plain.OpeningMessage.Question.Prompt != "How would you like to start?" {
		t.Fatalf("plain session = %d %+v %s", code, plain, body)
	}
}
