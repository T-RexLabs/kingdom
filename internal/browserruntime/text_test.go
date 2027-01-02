package browserruntime

import (
	"strings"
	"testing"
)

const articlePage = `<!doctype html><html><head><title>WAL Mode</title></head>
<body><nav><a href="/">Home</a><a href="/docs">Docs</a></nav>
<main><h1>Write-Ahead Logging</h1>
<p>The default method is a rollback journal.</p>
<p>WAL is <a href="/wal-faster">faster</a> in most cases.</p>
<script>document.write("")</script><style>p{color:red}</style>
<p hidden>Hidden text.</p>
</main><footer>Copyright</footer></body></html>`

// A page's readable text is its main content as a person sees it, then the
// links in it, and never its scripts or hidden text.
func TestReadableTextIsTheMainContentAndItsLinks(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(articlePage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/page")); err != nil {
		t.Fatal(err)
	}
	text, err := tab.ReadableText(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Write-Ahead Logging", "The default method is a rollback journal.", "WAL is faster in most cases.", "Links:", "faster: " + site.url("/wal-faster")} {
		if !strings.Contains(text, want) {
			t.Errorf("readable text lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"Copyright", "Hidden text", "color:red", "Home"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("readable text has %q:\n%s", unwanted, text)
		}
	}
}
