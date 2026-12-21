package openitems

import (
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func step(nodeID, class, structured string, minute int) StepOutput {
	return StepOutput{NodeID: nodeID, NodeClass: class, StructuredJSON: structured, CommittedAt: t0.Add(time.Duration(minute) * time.Minute)}
}

func TestRaisedItemsOrderAndIDs(t *testing.T) {
	got := RaisedItems([]StepOutput{
		step("security_validation", "validation_gates", `{"open_items":["s1"]}`, 5),
		step("plan_drafting", "plan_drafting", `{"open_items":["p1","p2"]}`, 1),
		step("quality_validation", "validation_gates", `{"open_items":["q1"]}`, 5),
		step("implementation", "delegated_execution", `{"open_items":["ignored"]}`, 3),
		step("execution_review", "execution_review", `{}`, 4),
	})
	want := []Raised{
		{"plan_drafting-1", "plan_drafting", "p1"},
		{"plan_drafting-2", "plan_drafting", "p2"},
		{"quality_validation-1", "quality_validation", "q1"},
		{"security_validation-1", "security_validation", "s1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RaisedItems = %+v", got)
	}
}

func TestListWithoutSummaryShowsItemsAsRaised(t *testing.T) {
	items, summarized := List([]StepOutput{
		step("plan_drafting", "plan_drafting", `{"open_items":["p1"]}`, 1),
		step("quality_validation", "validation_gates", `{"open_items":["q1"]}`, 5),
	})
	want := []Item{{"p1", []string{"plan_drafting"}}, {"q1", []string{"quality_validation"}}}
	if summarized || !reflect.DeepEqual(items, want) {
		t.Fatalf("List = %+v, %t", items, summarized)
	}
}

func TestListUsesTheSummaryAndKeepsUncoveredItems(t *testing.T) {
	items, summarized := List([]StepOutput{
		step("plan_drafting", "plan_drafting", `{"open_items":["approve limits","confirm currency"]}`, 1),
		step("quality_validation", "validation_gates", `{"open_items":["director must approve"]}`, 5),
		step("open_items", "open_items", `{"open_items":[{"text":"Approve lodging $200 per night.","covers":["plan_drafting-1","quality_validation-1","ghost-1"]}]}`, 6),
	})
	want := []Item{
		{"Approve lodging $200 per night.", []string{"plan_drafting", "quality_validation"}},
		{"confirm currency", []string{"plan_drafting"}},
	}
	if !summarized || !reflect.DeepEqual(items, want) {
		t.Fatalf("List = %+v, %t", items, summarized)
	}
}

func TestListLeavesOutSummaryItemsThatCoverNoRaisedItem(t *testing.T) {
	items, summarized := List([]StepOutput{
		step("plan_drafting", "plan_drafting", `{"open_items":["approve limits"]}`, 1),
		step("open_items", "open_items", `{"open_items":[{"text":"invented","covers":["ghost-1"]},{"text":"no ids","covers":null}]}`, 2),
	})
	want := []Item{{"approve limits", []string{"plan_drafting"}}}
	if !summarized || !reflect.DeepEqual(items, want) {
		t.Fatalf("List = %+v, %t", items, summarized)
	}
}

func TestListIgnoresASummaryOlderThanTheItems(t *testing.T) {
	items, summarized := List([]StepOutput{
		step("open_items", "open_items", `{"open_items":[{"text":"old","covers":["plan_drafting-1"]}]}`, 2),
		step("plan_drafting", "plan_drafting", `{"open_items":["new"]}`, 3),
	})
	if summarized || len(items) != 1 || items[0].Text != "new" {
		t.Fatalf("List = %+v, %t", items, summarized)
	}
}

func TestListWithNothingRaised(t *testing.T) {
	if items, summarized := List([]StepOutput{step("plan_drafting", "plan_drafting", `{}`, 1)}); items != nil || summarized {
		t.Fatalf("List = %+v, %t", items, summarized)
	}
}
