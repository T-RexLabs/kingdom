package openitems

import "testing"

func TestHeading(t *testing.T) {
	for _, tc := range []struct {
		line  string
		level int
		open  bool
	}{
		{"## Open Items", 2, true},
		{"### Open item", 3, true},
		{"# open items:", 1, true},
		{"## Open Items ##", 2, true},
		{"   #### Open Items", 4, true},
		{"## Open Items and risks", 2, false},
		{"## Plan", 2, false},
		{"##Open Items", 0, false},
		{"    ## Open Items", 0, false},
		{"####### Open Items", 0, false},
		{"Open Items:", 0, false},
		{"#", 1, false},
	} {
		level, open := Heading(tc.line)
		if level != tc.level || open != tc.open {
			t.Errorf("Heading(%q) = %d, %t; want %d, %t", tc.line, level, open, tc.level, tc.open)
		}
	}
}

func TestFence(t *testing.T) {
	for line, want := range map[string]bool{"```": true, "  ~~~md": true, "    ```": false, "`code`": false} {
		if got := Fence(line); got != want {
			t.Errorf("Fence(%q) = %t; want %t", line, got, want)
		}
	}
}

func TestExtract(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want []string
	}{
		{"plan with a section between others", "## Plan\n- step\n\n## Open Items\n- The studio director must approve the limits.\n- Confirm the currency.\n\n## Verification\n- check", []string{"The studio director must approve the limits.", "Confirm the currency."}},
		{"continuation and nested list stay in the item", "### Open Items\n1. Approve the limits:\n   - lodging $200\n   - meals $60\n2. Confirm\n   the currency.", []string{"Approve the limits:\n   - lodging $200\n   - meals $60", "Confirm\n   the currency."}},
		{"text without a list is one item", "VERDICT: PASS\n\nFine.\n\n## Open Items\nThe director must approve the limits.", []string{"The director must approve the limits."}},
		{"placeholder is not an item", "## Open Items\n- None.", nil},
		{"deeper heading stays in the section", "## Open Items\n- a\n### Detail\n- b\n## Next\n- c", []string{"a", "b"}},
		{"heading inside a fence is ignored", "```\n## Open Items\n- x\n```", nil},
		{"no section", "## Plan\n- step", nil},
		{"two sections", "## Open Items\n- a\n## Other\n## Open item\n- b", []string{"a", "b"}},
	} {
		got := Extract(tc.text)
		if len(got) != len(tc.want) {
			t.Errorf("%s: Extract = %q; want %q", tc.name, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: item %d = %q; want %q", tc.name, i, got[i], tc.want[i])
			}
		}
	}
}

func TestParseSummary(t *testing.T) {
	raised := map[string]bool{"plan_drafting-1": true, "quality_validation-1": true}
	got := ParseSummary("## Open Items\n- Approve lodging $200 per night. [plan_drafting-1, quality_validation-1, unknown-9]\n- Item without ids.\n- Brackets [inside] the text [plan_drafting-1]", raised)
	want := []Summarized{
		{Text: "Approve lodging $200 per night.", Covers: []string{"plan_drafting-1", "quality_validation-1"}},
		{Text: "Item without ids.", Covers: nil},
		{Text: "Brackets [inside] the text", Covers: []string{"plan_drafting-1"}},
	}
	if len(got) != len(want) {
		t.Fatalf("ParseSummary = %+v", got)
	}
	for i := range want {
		if got[i].Text != want[i].Text || len(got[i].Covers) != len(want[i].Covers) {
			t.Errorf("item %d = %+v; want %+v", i, got[i], want[i])
			continue
		}
		for j := range want[i].Covers {
			if got[i].Covers[j] != want[i].Covers[j] {
				t.Errorf("item %d covers = %v; want %v", i, got[i].Covers, want[i].Covers)
			}
		}
	}
}

func TestCollectorMatchesExtractAcrossWriteBoundaries(t *testing.T) {
	text := "VERDICT: PASS\n\n## Open Items\n- The studio director must approve the limits.\n- Confirm the currency.\n## Next\nx"
	want := Extract(text)
	for size := 1; size <= len(text); size++ {
		var c Collector
		for i := 0; i < len(text); i += size {
			_, _ = c.Write([]byte(text[i:min(i+size, len(text))]))
		}
		got := c.Items()
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("chunk size %d: %q; want %q", size, got, want)
		}
	}
}
