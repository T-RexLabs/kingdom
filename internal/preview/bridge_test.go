package preview

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func injected(t *testing.T, body io.Reader) string {
	t.Helper()
	out, err := io.ReadAll(withBridge(io.NopCloser(body)))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The script goes right after the opening head tag, once, whatever the
// tag's case or attributes, and the rest of the page is untouched.
func TestBridgeGoesAfterTheHeadTag(t *testing.T) {
	page := `<!doctype html><html lang="en"><HEAD data-x="1"><title>App</title></head><body><head>not a tag here</head></body></html>`
	got := injected(t, strings.NewReader(page))
	want := `<!doctype html><html lang="en"><HEAD data-x="1">` + bridgeTag + `<title>App</title></head><body><head>not a tag here</head></body></html>`
	if got != want {
		t.Fatalf("page\n%s\nwant\n%s", got, want)
	}
}

// A page that arrives a byte at a time, as a stream may, gets the same.
func TestBridgeSurvivesASplitHeadTag(t *testing.T) {
	page := `<html><head><meta charset="utf-8"></head><body>hi</body></html>`
	got := injected(t, iotest.OneByteReader(strings.NewReader(page)))
	if want := `<html><head>` + bridgeTag + `<meta charset="utf-8"></head><body>hi</body></html>`; got != want {
		t.Fatalf("page %s, want %s", got, want)
	}
}

// <header> is not <head>; without a head tag before the body the script
// follows the html tag, and a fragment without either passes unchanged.
func TestBridgeWithoutAHeadTag(t *testing.T) {
	for page, want := range map[string]string{
		`<html><body><header>x</header></body></html>`: `<html>` + bridgeTag + `<body><header>x</header></body></html>`,
		`<p>fragment</p>`: `<p>fragment</p>`,
		``:                ``,
	} {
		if got := injected(t, strings.NewReader(page)); got != want {
			t.Fatalf("page %q became %q, want %q", page, got, want)
		}
	}
}

// Past the first bytes of a page the bridge gives up, so a huge or odd page
// streams through as it came.
func TestBridgeLooksOnlyAtThePageStart(t *testing.T) {
	page := strings.Repeat("x", bridgeScanLimit+10) + "<html><head></head></html>"
	if got := injected(t, strings.NewReader(page)); got != page {
		t.Fatal("a head tag past the scan limit was changed")
	}
}

// The script reports only to Kingdom's UI origin and is the same file for
// every page of the preview.
func TestBridgeScriptNamesTheUIOrigin(t *testing.T) {
	script := bridgeScript("http://127.0.0.1:47100")
	if !strings.Contains(script, `"http://127.0.0.1:47100"`) || strings.Contains(script, bridgeOriginPlaceholder) {
		t.Fatalf("script does not name the UI origin:\n%s", script)
	}
}
