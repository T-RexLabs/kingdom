package acp

import (
	"encoding/json"
	"strings"
	"testing"
)

// Every tool Kingdom offers names what it acts on, read from its full input.
func TestToolTargetNamesWhatEachToolActsOn(t *testing.T) {
	patch := "*** Begin Patch\n*** Update File: web/app.ts\n@@\n-a\n *** Add File: not-a-header.ts\n+b\n*** Add File: web/new.ts\n+c\n*** Delete File: web/old.ts\n*** End Patch"
	for _, tc := range []struct{ tool, input, want string }{
		{"read", `{"path":"src/main.go","offset":10}`, "src/main.go"},
		{"write", `{"content":"` + strings.Repeat("x", 6000) + `","path":"src/app.ts"}`, "src/app.ts"},
		{"edit", `{"path":"src/app.ts","oldString":"a","newString":"b"}`, "src/app.ts"},
		{"glob", `{"pattern":"**/*.ts","path":"web"}`, "**/*.ts in web"},
		{"glob", `{"pattern":"**/*","path":"/Users/someone/project/app"}`, "**/* in app"},
		{"glob", `{"pattern":"**/*","path":"."}`, "**/*"},
		{"glob", `{"pattern":"**/*.ts"}`, "**/*.ts"},
		{"grep", `{"pattern":"TODO","path":"internal/"}`, "TODO in internal"},
		{"patch", mustJSON(t, map[string]string{"patchText": patch}), "web/app.ts and 2 more"},
		{"patch", mustJSON(t, map[string]string{"patchText": "*** Begin Patch\n*** Update File: a.go\n*** Move to: b.go\n*** End Patch"}), "a.go and 1 more"},
		{"shell", `{"command":"go test ./...","timeout":1000}`, "go test ./..."},
		{"shell", mustJSON(t, map[string]string{"command": "cat > notes.md <<'EOF'\n" + strings.Repeat("line\n", 8000) + "EOF"}), "cat > notes.md <<'EOF'…"},
		{"shell", mustJSON(t, map[string]string{"command": strings.Repeat("a", 300)}), strings.Repeat("a", 119) + "…"},
		{"read", `{"offset":10}`, ""},
		{"read", `not json`, ""},
		{"unknown", `{"path":"src/main.go"}`, ""},
	} {
		if got := ToolTarget(tc.tool, tc.input); got != tc.want {
			t.Errorf("ToolTarget(%s, %.60s) = %q, want %q", tc.tool, tc.input, got, tc.want)
		}
	}
}

func TestToolActivityLabelUsesFriendlyVerbsAndTargets(t *testing.T) {
	for _, tc := range []struct{ tool, status, target, want string }{
		{"shell", "running", "go test ./...", "Running go test ./..."},
		{"shell", "completed", "go test ./...", "Ran go test ./..."},
		{"patch", "completed", "web/app.ts and 2 more", "Edited web/app.ts and 2 more"},
		{"glob", "completed", "**/*", "Listed **/*"},
		{"read", "error", "src/main.go", "read failed for src/main.go"},
		{"read", "completed", "", "Completed read"},
	} {
		if got := ToolActivityLabel(tc.tool, tc.status, tc.target, ""); got != tc.want {
			t.Errorf("ToolActivityLabel(%s, %s, %q) = %q, want %q", tc.tool, tc.status, tc.target, got, tc.want)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPhaseActivityLabelIncludesProviderLaunchLifecycle(t *testing.T) {
	tests := map[string]string{
		"preparation_admitted":  "Preparation queued",
		"workspace_preparing":   "Preparing workspace",
		"workspace_prepared":    "Workspace prepared",
		"provider_launching":    "Launching provider",
		"provider_session_open": "Opening provider session",
		"finalizing":            "Finalizing response",
	}

	for phase, want := range tests {
		got, ok := PhaseActivityLabel(phase)
		if !ok {
			t.Fatalf("expected phase %q to be recognized", phase)
		}
		if got != want {
			t.Fatalf("expected phase %q label %q, got %q", phase, want, got)
		}
	}
}

func TestNormalizeProgressActivityLabelRewritesProviderStepStarted(t *testing.T) {
	got, ok := NormalizeProgressActivityLabel("Provider step started")
	if !ok {
		t.Fatalf("expected progress label to be recognized")
	}
	if got != "Processing" {
		t.Fatalf("expected normalized progress label, got %q", got)
	}
}

func TestToolActivityLabelTodowriteShowsChecklistProgress(t *testing.T) {
	input := `{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"},{"content":"c","status":"pending"},{"content":"d","status":"completed"}]}`
	got := ToolActivityLabel("todowrite", "completed", "", input)
	if got != "Updated tasks · 2 of 4" {
		t.Fatalf("ToolActivityLabel(todowrite) = %q, want %q", got, "Updated tasks · 2 of 4")
	}
}

func TestToolActivityLabelTodowriteFallsBackWithoutTodos(t *testing.T) {
	if got := ToolActivityLabel("todowrite", "completed", "", ""); got != "Updated tasks" {
		t.Fatalf("empty todowrite label = %q, want %q", got, "Updated tasks")
	}
	if got := ToolActivityLabel("todowrite", "completed", "", "not json"); got != "Updated tasks" {
		t.Fatalf("malformed todowrite label = %q, want %q", got, "Updated tasks")
	}
}

func TestToolActivityLabelNamesAShowcaseByItsTitle(t *testing.T) {
	// The page comes first and is larger than a preview keeps.
	input := mustJSON(t, map[string]string{"html": strings.Repeat("<p>Hi</p>", 1000), "title": "Signup mockup"})
	target := ToolTarget("showcase_publish", input)
	if label := ToolActivityLabel("showcase_publish", "completed", target, ""); label != "Published Signup mockup" {
		t.Fatalf("completed label %q", label)
	}
	if label := ToolActivityLabel("showcase_publish", "running", target, ""); label != "Publishing Signup mockup" {
		t.Fatalf("running label %q", label)
	}
}

// A page call is named by what it did on the page: its path, the text typed
// or the key pressed, never a snapshot's ref, which means nothing to people.
func TestToolActivityLabelsNamePageCalls(t *testing.T) {
	for _, test := range []struct {
		tool, input, running, completed string
	}{
		{"page_open", `{"path":"/settings?tab=2"}`, "Opening /settings?tab=2", "Opened /settings?tab=2"},
		{"page_open", `{}`, "Opening /", "Opened /"},
		{"page_open", `{"showcase":"Signup mockup"}`, "Opening the showcase Signup mockup", "Opened the showcase Signup mockup"},
		{"page_snapshot", `{}`, "Reading the page", "Read the page"},
		{"page_click", `{"ref":"e12"}`, "Clicking on the page", "Clicked on the page"},
		{"page_type", `{"ref":"e4","text":"ada@example.com","submit":true}`, "Typing ada@example.com", "Typed ada@example.com"},
		{"page_press", `{"key":"Escape"}`, "Pressing Escape", "Pressed Escape"},
		{"page_resize", `{"width":390,"height":844}`, "Resizing the page to 390×844", "Resized the page to 390×844"},
		{"page_console", `{}`, "Reading the page's console", "Read the page's console"},
		{"page_screenshot", `{}`, "Taking a screenshot", "Took a screenshot"},
		{"page_screenshot", `{"fullPage":true}`, "Taking a screenshot of the full page", "Took a screenshot of the full page"},
		{"page_screenshot", `{"ref":"e3"}`, "Taking a screenshot of an element", "Took a screenshot of an element"},
		{"run_list", `{}`, "Listing the runs", "Listed the runs"},
		{"run_open", `{"run":"run_1","path":"/about"}`, "Opening /about of a run", "Opened /about of a run"},
		{"run_open", `{"run":"run_1"}`, "Opening / of a run", "Opened / of a run"},
		{"run_open", `{"run":"run_1","showcase":"Mockup"}`, "Opening the showcase Mockup of a run", "Opened the showcase Mockup of a run"},
		{"screenshot_view", `{"screenshot":"cap_1"}`, "Viewing a screenshot", "Viewed a screenshot"},
	} {
		// A call whose input has not arrived yet reads whole too.
		if label := ToolActivityLabel(test.tool, "pending", "", ""); strings.HasSuffix(label, " to") || !strings.Contains(label, " ") {
			t.Fatalf("%s pending: %q", test.tool, label)
		}
		target := ToolTarget(test.tool, test.input)
		if label := ToolActivityLabel(test.tool, "running", target, test.input); label != test.running {
			t.Fatalf("%s %s running: %q, want %q", test.tool, test.input, label, test.running)
		}
		if label := ToolActivityLabel(test.tool, "completed", target, test.input); label != test.completed {
			t.Fatalf("%s %s completed: %q, want %q", test.tool, test.input, label, test.completed)
		}
	}
}
