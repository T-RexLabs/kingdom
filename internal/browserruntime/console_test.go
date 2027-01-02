package browserruntime

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const consolePage = `<!doctype html><title>Console</title>
<button id="alert" onclick="alert('Saved!')">Alert</button>
<button id="confirm" onclick="document.title = confirm('Sure?') ? 'yes' : 'no'">Confirm</button>
<script>console.log("fine"); console.warn("careful"); console.error("boom: widget failed");
setTimeout(() => { throw new Error("late failure") }, 0);
fetch("/missing").catch(() => {});</script>`

// consoleText joins the entries for matching.
func consoleText(entries []ConsoleEntry) string {
	var lines []string
	for _, entry := range entries {
		lines = append(lines, string(entry.Kind)+": "+entry.Text)
	}
	return strings.Join(lines, "\n")
}

// waitConsole waits until the tab has logged an entry with each of texts,
// and returns the entries and how many were dropped until then.
func waitConsole(t *testing.T, tab *Tab, texts ...string) ([]ConsoleEntry, int) {
	t.Helper()
	var seen []ConsoleEntry
	dropped := 0
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		entries, more := tab.ConsoleErrors()
		seen, dropped = append(seen, entries...), dropped+more
		if !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(consoleText(seen), text) }) {
			return seen, dropped
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no console entries with %q in:\n%s", texts, consoleText(seen))
	return nil, 0
}

// ConsoleErrors returns what went wrong since the last call: console errors,
// uncaught exceptions, failed loads and the dialogs it dismissed.
func TestConsoleErrorsAndDialogs(t *testing.T) {
	launcher := testLauncher(t)
	page := htmlHandler(consolePage)
	site := site(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		page.ServeHTTP(w, r)
	}))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	entries, _ := waitConsole(t, tab, "late failure", "404")
	text := consoleText(entries)
	if !strings.Contains(text, "error: boom: widget failed") || !regexp.MustCompile(`(?m)^exception: .*late failure`).MatchString(text) {
		t.Fatalf("missing the console error or the exception in:\n%s", text)
	}
	// A failed load names what failed to load: the browser's own text names
	// only the error.
	if !strings.Contains(text, site.url("/missing")) {
		t.Fatalf("the failed load does not name its address in:\n%s", text)
	}
	if strings.Contains(text, "fine") || strings.Contains(text, "careful") {
		t.Fatalf("logs and warnings are not errors:\n%s", text)
	}
	if again, _ := tab.ConsoleErrors(); len(again) != 0 {
		t.Fatalf("entries returned twice:\n%s", consoleText(again))
	}
	// A page dialog never blocks the tab: it is dismissed and reported.
	snapshot := snapshotOf(t, tab)
	if _, err := tab.Click(t.Context(), refOf(t, snapshot, `button "Alert"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Click(t.Context(), refOf(t, snapshot, `button "Confirm"`)); err != nil {
		t.Fatal(err)
	}
	dialogs, _ := waitConsole(t, tab, "Sure?")
	text = consoleText(dialogs)
	if !strings.Contains(text, "dialog: alert: Saved!") || !strings.Contains(text, "dialog: confirm: Sure?") {
		t.Fatalf("dialogs were not reported:\n%s", text)
	}
}

func TestConsoleKeepsABoundedTail(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(`<!doctype html><title>Flood</title><script>
for (let i = 0; i < 300; i++) console.error("error " + i + " " + "x".repeat(5000));
console.error("last");</script>`))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	entries, dropped := waitConsole(t, tab, "last")
	if len(entries) > maxConsoleEntries || dropped == 0 || len(entries)+dropped != 301 {
		t.Fatalf("kept %d entries and dropped %d, want at most %d kept of 301", len(entries), dropped, maxConsoleEntries)
	}
	if last := entries[len(entries)-1]; last.Text != "last" {
		t.Fatalf("the newest entry is %q, want the last one", last.Text)
	}
	for _, entry := range entries {
		if len(entry.Text) > maxConsoleText+len("…") {
			t.Fatalf("an entry of %d bytes was kept", len(entry.Text))
		}
	}
}
