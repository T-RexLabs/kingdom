package rexytest

import (
	"encoding/json"
	"os"
	"strings"
)

func runInstalledWorkflowFixture(turn workflowFixtureTurn) {
	if turn.Invocation == "" || turn.System == "" || len(turn.Messages) == 0 || turn.Messages[0].Kind != "request" {
		os.Exit(6)
	}
	prompt := turn.Messages[0].Text
	if !strings.Contains(prompt, "Rexy installed workflow fixture") {
		os.Exit(6)
	}
	assignment, _, _ := strings.Cut(prompt, "\n\n")
	tool, arguments, result, reply := installedAssignment(assignment)
	if strings.Contains(prompt, "Verify guarded shell with the fixture.") && strings.Contains(assignment, "- Assignment: Validation Gates") {
		tool = "shell"
		arguments = `{"command":"cat fixture.txt; exit 7"}`
		result = "Exit code: 7\nExited with code 7.\nFixture workspace edited.\n"
	}
	if len(turn.Messages) == 1 {
		for _, offer := range turn.Tools {
			if offer.Name == tool {
				emitWorkflowCall(turn.Invocation, tool, arguments)
				return
			}
		}
		os.Exit(8)
	}
	if len(turn.Messages) < 3 || turn.Messages[1].Kind != "tool_intent" ||
		turn.Messages[2].Kind != "tool_result" || turn.Messages[1].ActionID != "turn-1-call-1" ||
		turn.Messages[2].ActionID != turn.Messages[1].ActionID || turn.Messages[2].Text != result {
		os.Exit(9)
	}
	if tool == "edit" && strings.Contains(prompt, "Verify restart with the fixture.") {
		if !continueWorkflowFixture(turn) {
			return
		}
	} else if len(turn.Messages) != 3 {
		os.Exit(9)
	}
	event := rexyEvent{Kind: "reply", Invocation: turn.Invocation, ID: "fixture-response", Text: reply}
	if err := json.NewEncoder(os.Stdout).Encode(event); err != nil {
		os.Exit(7)
	}
}

func installedAssignment(assignment string) (tool, arguments, result, reply string) {
	tool = "read"
	arguments = `{"path":"fixture.txt"}`
	result = "Fixture workspace contents.\n"
	switch {
	case strings.Contains(assignment, "- Assignment: Advisor Consultation"):
		reply = "Keep the requested fixture edit small and verify the resulting text."
	case strings.Contains(assignment, "- Assignment: Advisory Synthesis"):
		reply = "Replace only the fixture line and read back the result."
	case strings.Contains(assignment, "- Assignment: Plan Drafting"):
		reply = "## Plan\nReplace the fixture line and verify its contents.\n\n## Open Items\n- Confirm the fixture wording."
	case strings.Contains(assignment, "- Assignment: Delegated Execution"):
		tool = "edit"
		arguments = `{"path":"fixture.txt","operation":"replace","old_text":"Fixture workspace contents.","new_text":"Fixture workspace edited."}`
		result = "File contains the requested edit."
		reply = "Updated the fixture line."
	case strings.Contains(assignment, "- Assignment: Execution Review"), strings.Contains(assignment, "- Assignment: Validation Gates"):
		result = "Fixture workspace edited.\n"
		reply = "VERDICT: PASS\nThe requested fixture line is present."
	case strings.Contains(assignment, "- Assignment: Open Items"):
		result = "Fixture workspace edited.\n"
		reply = "## Open Items\n- Confirm the fixture wording."
	default:
		os.Exit(6)
	}
	return tool, arguments, result, reply
}
