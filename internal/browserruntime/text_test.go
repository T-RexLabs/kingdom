package browserruntime

import (
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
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

const listingPage = `<!doctype html><html><head><title>Posts</title></head>
<body><header>Site banner</header><nav><a href="/">Home</a></nav>
<article><h2>First post</h2></article>
<article><section><header><h3>Second post</h3></header><p>Its body.</p></section></article>
<footer>Copyright</footer></body></html>`

// A page without a main landmark reads as its body without the page's own
// banner, navigation and footer: every article, and a section's own header,
// stay, and the page's styles are as they were.
func TestReadableTextOfAListingPage(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(listingPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	text, err := tab.ReadableText(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"First post", "Second post", "Its body."} {
		if !strings.Contains(text, want) {
			t.Errorf("readable text lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"Site banner", "Home", "Copyright"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("readable text has %q:\n%s", unwanted, text)
		}
	}
	styled, err := tab.ReadableText(t.Context())
	if err != nil || styled != text {
		t.Fatalf("reading twice differs: %v", err)
	}
	if left, err := run(tab, t.Context(), chromedp.Evaluate[string](`[...document.querySelectorAll("[style]")].map((e) => e.outerHTML.slice(0, 80)).join(" | ")`)); err != nil || left != "" {
		t.Fatalf("the page kept style attributes: %s %v", left, err)
	}
}
