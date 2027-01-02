package browserruntime

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// snapshotPage covers the usual page parts: links, buttons, headings, a
// labelled field, a checkbox, text, a list, a select, an image and a
// disabled button.
const snapshotPage = `<!doctype html><html><head><title>Proto</title>
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>body{font-family:sans-serif;margin:0} nav{display:flex;gap:1rem;padding:1rem}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:1rem;padding:1rem}</style></head>
<body><nav><a href="#a">Home</a><a href="#b">Runs</a><button id="go">Start Run</button></nav>
<main><h1>Dashboard</h1><div class="grid">
<section><h2>Card One</h2><label>Name <input id="n" placeholder="Your name"></label></section>
<section><h2>Card Two</h2><input type="checkbox" id="c" aria-label="Enable" checked></section>
<section><h2>Card Three</h2><p>Plain text in a card.</p></section></div>
<ul><li>First item</li><li>Second <a href="#x">link</a> item</li></ul>
<select aria-label="Theme"><option>Light</option><option selected>Dark</option></select>
<img alt="Logo" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">
<button disabled>Archive</button>
</main>
<script>document.getElementById("go").onclick = () => { document.querySelector("h1").textContent = "Clicked" };</script></body></html>`

// snapshotGolden is the snapshot of snapshotPage. It follows the shape of
// Playwright's ARIA snapshot of the same page, without its generic wrappers,
// with Chrome's role names, and with link addresses relative to the page's
// origin.
const snapshotGolden = `- navigation [ref=eN]
  - link "Home" [ref=eN]
    - /url: /#a
  - link "Runs" [ref=eN]
    - /url: /#b
  - button "Start Run" [ref=eN]
- main [ref=eN]
  - heading "Dashboard" [level=1] [ref=eN]
  - heading "Card One" [level=2] [ref=eN]
  - text: Name
  - textbox "Name" [ref=eN]
  - heading "Card Two" [level=2] [ref=eN]
  - checkbox "Enable" [checked] [ref=eN]
  - heading "Card Three" [level=2] [ref=eN]
  - paragraph [ref=eN]: Plain text in a card.
  - list [ref=eN]
    - listitem [ref=eN]: First item
    - listitem [ref=eN]
      - text: Second
      - link "link" [ref=eN]
        - /url: /#x
      - text: item
  - combobox "Theme" [ref=eN]: Dark
    - option "Light" [ref=eN]
    - option "Dark" [selected] [ref=eN]
  - image "Logo" [ref=eN]
  - button "Archive" [disabled] [ref=eN]
`

var refPattern = regexp.MustCompile(`\[ref=e\d+\]`)

func TestSnapshotFollowsPlaywrightsShape(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(snapshotPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	snapshot, err := tab.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := refPattern.ReplaceAllString(snapshot, "[ref=eN]"); got != snapshotGolden {
		t.Fatalf("snapshot:\n%s\nwant:\n%s", got, snapshotGolden)
	}
	t.Logf("snapshot:\n%s", snapshot)
}

// refOf returns the ref on the first snapshot line that contains text.
func refOf(t *testing.T, snapshot, text string) string {
	t.Helper()
	for line := range strings.Lines(snapshot) {
		if strings.Contains(line, text) {
			if ref := regexp.MustCompile(`\[ref=(e\d+)\]`).FindStringSubmatch(line); ref != nil {
				return ref[1]
			}
		}
	}
	t.Fatalf("no ref for %q in:\n%s", text, snapshot)
	return ""
}

func snapshotOf(t *testing.T, tab *Tab) string {
	t.Helper()
	snapshot, err := tab.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestClickByRef(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(snapshotPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Click(t.Context(), refOf(t, snapshotOf(t, tab), `button "Start Run"`)); err != nil {
		t.Fatal(err)
	}
	if snapshot := snapshotOf(t, tab); !strings.Contains(snapshot, `heading "Clicked" [level=1]`) {
		t.Fatalf("the click did not reach the page:\n%s", snapshot)
	}
}

const formPage = `<!doctype html><title>Form</title>
<form id="f"><label>Name <input id="name" value="draft"></label><button>Send</button></form>
<h1 id="out">Waiting</h1><button id="other">Other</button>
<script>document.getElementById("f").onsubmit = event => { event.preventDefault();
document.getElementById("out").textContent = "Hello " + document.getElementById("name").value }</script>`

// Type replaces what the field holds, as a person who selects it and types
// would, and submit presses Enter.
func TestTypeReplacesTheFieldAndSubmits(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(formPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	field := refOf(t, snapshotOf(t, tab), `textbox "Name"`)
	if _, err := tab.Type(t.Context(), field, "Ada", true); err != nil {
		t.Fatal(err)
	}
	if snapshot := snapshotOf(t, tab); !strings.Contains(snapshot, `heading "Hello Ada"`) {
		t.Fatalf("the form was not submitted with the new text:\n%s", snapshot)
	}
	if _, err := tab.Type(t.Context(), refOf(t, snapshotOf(t, tab), `textbox "Name"`), "Grace", false); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, tab)
	if !strings.Contains(snapshot, `textbox "Name" [ref=`) || !strings.Contains(snapshot, `: Grace`) || !strings.Contains(snapshot, `heading "Hello Ada"`) {
		t.Fatalf("typing without submit:\n%s", snapshot)
	}
}

func TestPressAndResize(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(formPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Press(t.Context(), "Tab"); err != nil {
		t.Fatal(err)
	}
	if focused, err := chromedp.Run(tab.ctx, chromedp.Evaluate[string](`document.activeElement.id`)); err != nil || focused != "name" {
		t.Fatalf("focus after Tab = %q, %v", focused, err)
	}
	if _, err := tab.Press(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	// Tabbing into a field selects its text, so the key replaces it.
	if value, err := chromedp.Run(tab.ctx, chromedp.Evaluate[string](`document.getElementById("name").value`)); err != nil || value != "x" {
		t.Fatalf("value after pressing x = %q, %v", value, err)
	}
	if _, err := tab.Press(t.Context(), "NoSuchKey"); err == nil {
		t.Fatal("an unknown key was pressed")
	}
	if err := tab.Resize(t.Context(), 390, 844); err != nil {
		t.Fatal(err)
	}
	if width, err := chromedp.Run(tab.ctx, chromedp.Evaluate[int](`window.innerWidth`)); err != nil || width != 390 {
		t.Fatalf("width after resize = %d, %v", width, err)
	}
	for _, size := range [][2]int{{0, 800}, {390, 100000}} {
		if err := tab.Resize(t.Context(), size[0], size[1]); err == nil {
			t.Fatalf("resize to %v was accepted", size)
		}
	}
}

// A ref is valid while its element is on the page and the tab's last
// snapshot named it.
func TestStaleRefs(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(formPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Click(t.Context(), "e1"); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref before any snapshot: %v", err)
	}
	snapshot := snapshotOf(t, tab)
	other := refOf(t, snapshot, `button "Other"`)
	if _, err := tab.Click(t.Context(), "e999999"); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref the snapshot did not name: %v", err)
	}
	if _, err := tab.Click(t.Context(), "button"); err == nil || errors.Is(err, ErrStaleRef) {
		t.Fatalf("a malformed ref: %v", err)
	}
	if _, err := chromedp.Run(tab.ctx, chromedp.Evaluate[any](`document.getElementById("other").remove()`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Click(t.Context(), other); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref of a removed element: %v", err)
	}
	field := refOf(t, snapshotOf(t, tab), `textbox "Name"`)
	if err := tab.Navigate(t.Context(), site.url("/again")); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Type(t.Context(), field, "x", false); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref from before a navigation: %v", err)
	}
}

// A click that starts a navigation settles once the next page has loaded,
// and the tab then reports that page.
func TestSettleWaitsForTheNavigationAClickStarts(t *testing.T) {
	launcher := testLauncher(t)
	pages := http.NewServeMux()
	pages.Handle("/", htmlHandler(`<!doctype html><title>First</title><a href="/next">Next</a>`))
	pages.HandleFunc("/next", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		htmlHandler(`<!doctype html><title>Second</title><h1>Next page</h1>`).ServeHTTP(w, r)
	})
	site := site(t, pages)
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Click(t.Context(), refOf(t, snapshotOf(t, tab), `link "Next"`)); err != nil {
		t.Fatal(err)
	}
	if err := tab.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	page, err := tab.Page(t.Context())
	if err != nil || page.Address != site.url("/next") || page.Title != "Second" {
		t.Fatalf("page %+v, %v", page, err)
	}
	if snapshot := snapshotOf(t, tab); !strings.Contains(snapshot, `heading "Next page"`) {
		t.Fatalf("the snapshot is not of the next page:\n%s", snapshot)
	}
}
