package orchestration

import "testing"

func TestAgentOutputDropsOnlyTheOpenItemsSection(t *testing.T) {
	plan := "## Plan\n\n### Steps\n1. Draft the policy.\n\n### Open Items\n- The studio director must approve the limits.\n\n### Verification\n- Check the word count."
	got := stripAgentOutput(plan)
	want := "## Plan\n\n### Steps\n1. Draft the policy.\n\n### Verification\n- Check the word count."
	if got != want {
		t.Fatalf("agent output:\n%s\nwant:\n%s", got, want)
	}
	if kept := stripControlCommandLines(plan); kept != plan {
		t.Fatalf("text a person wrote lost its Open Items section:\n%s", kept)
	}
}

func TestAgentOutputKeepsOpenItemsHeadingsInsideCode(t *testing.T) {
	text := "Example:\n```md\n## Open Items\n- sample\n```\nDone."
	if got := stripAgentOutput(text); got != text {
		t.Fatalf("heading inside a code fence was dropped:\n%s", got)
	}
}
