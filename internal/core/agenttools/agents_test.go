package agenttools

import (
	"slices"
	"testing"
)

func TestEveryReadProfileCanSearchWithoutGainingOtherCapabilities(t *testing.T) {
	for _, agent := range []string{"planning-assistant", "plan-author", "architecture-advisor", "reviewer", "coordinator", "builder", "qa-validator", "security-validator", "ux-reviewer"} {
		t.Run(agent, func(t *testing.T) {
			actions := Permissions(agent)
			for _, action := range []string{"read", "glob", "grep"} {
				if !slices.Contains(actions, action) {
					t.Errorf("%s cannot %s", agent, action)
				}
			}
			// No role grants search: a request's Internet Access does, when its
			// profile is made.
			for _, action := range []string{"webfetch", "websearch", "subagent"} {
				if slices.Contains(actions, action) {
					t.Errorf("%s unexpectedly permits %s", agent, action)
				}
			}
			if slices.Contains(actions, "edit") != (agent == "builder") {
				t.Fatal("write authority changed")
			}
			wantShell := agent == "builder" || agent == "qa-validator" || agent == "security-validator" || agent == "ux-reviewer"
			if slices.Contains(actions, "shell") != wantShell || RunsCommands(agent) != wantShell {
				t.Fatal("shell authority changed")
			}
			wantShowcase := agent == "builder" || agent == "plan-author" || agent == "planning-assistant"
			if slices.Contains(actions, "showcase") != wantShowcase {
				t.Fatalf("showcase permitted %t, want %t", slices.Contains(actions, "showcase"), wantShowcase)
			}
			// Agents of a run open their own run's pages; the planner opens any
			// run's with run_open, after run_list, and web pages with
			// page_open. All act on the page they opened with the other page
			// tools.
			wantOpen := agent == "builder" || agent == "plan-author" || agent == "planning-assistant" || agent == "reviewer" || agent == "qa-validator" || agent == "security-validator" || agent == "ux-reviewer"
			wantRuns := agent == "planning-assistant"
			if slices.Contains(actions, "page_open") != wantOpen {
				t.Fatalf("page_open permitted %t, want %t", slices.Contains(actions, "page_open"), wantOpen)
			}
			if slices.Contains(actions, "runs") != wantRuns {
				t.Fatalf("runs permitted %t, want %t", slices.Contains(actions, "runs"), wantRuns)
			}
			if slices.Contains(actions, "page") != (wantOpen || wantRuns) {
				t.Fatalf("page permitted %t, want %t", slices.Contains(actions, "page"), wantOpen || wantRuns)
			}
			for _, action := range []string{"screenshot", "run_screenshot"} {
				if slices.Contains(actions, action) {
					t.Fatalf("%s is granted only for a model that accepts images", action)
				}
			}
		})
	}
}
