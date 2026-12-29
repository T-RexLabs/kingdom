package browserruntime

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// evidenceEnv names a folder for the screenshots the tests take.
const evidenceEnv = "KINGDOM_TEST_BROWSER_EVIDENCE"

const screenshotPage = `<!doctype html><title>Shots</title>
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>body{margin:0;font-family:sans-serif} header{background:#223;color:#fff;padding:1rem}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:1rem;padding:1rem}
.card{border:1px solid #ccc;border-radius:8px;padding:1rem;height:120px}
#badge{display:block;width:300px;height:120px;background:#c33;margin:1rem}
#tall{height:3000px;background:linear-gradient(#fff,#88f)}</style>
<header><h1>Dashboard</h1></header><div class="grid"><div class="card">One</div><div class="card">Two</div><div class="card">Three</div></div>
<span id="badge" role="img" aria-label="Badge"></span><div id="tall"></div>`

func decode(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode screenshot: %v", err)
	}
	return img
}

func saveEvidence(t *testing.T, name string, data []byte) {
	if dir := os.Getenv(evidenceEnv); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScreenshots(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(screenshotPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	shoot := func(options ScreenshotOptions) (Screenshot, image.Image) {
		t.Helper()
		started := time.Now()
		shot, err := tab.Screenshot(t.Context(), options)
		if err != nil {
			t.Fatal(err)
		}
		img := decode(t, shot.PNG)
		if img.Bounds().Size() != image.Pt(shot.Width, shot.Height) {
			t.Fatalf("a %dx%d screenshot reports %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), shot.Width, shot.Height)
		}
		name := fmt.Sprintf("%dx%d-full%v-ref%v.png", shot.Width, shot.Height, options.FullPage, options.Ref != "")
		t.Logf("%s: %d KB in %v", name, len(shot.PNG)/1024, time.Since(started).Round(time.Millisecond))
		saveEvidence(t, name, shot.PNG)
		return shot, img
	}
	for _, size := range [][2]int{{1280, 800}, {390, 844}} {
		if err := tab.Resize(t.Context(), size[0], size[1]); err != nil {
			t.Fatal(err)
		}
		if shot, _ := shoot(ScreenshotOptions{}); shot.Width != size[0] || shot.Height != size[1] || shot.Cut {
			t.Fatalf("viewport screenshot at %v is %+v", size, shot)
		}
	}
	if err := tab.Resize(t.Context(), 800, 600); err != nil {
		t.Fatal(err)
	}
	if full, _ := shoot(ScreenshotOptions{FullPage: true}); full.Width != 800 || full.Height < 3000 || full.Cut {
		t.Fatalf("full-page screenshot is %+v", full)
	}
	badge := refOf(t, snapshotOf(t, tab), `image "Badge"`)
	shot, element := shoot(ScreenshotOptions{Ref: badge})
	if shot.Width != 300 || shot.Height != 120 {
		t.Fatalf("element screenshot is %+v", shot)
	}
	if r, g, b, _ := element.At(150, 60).RGBA(); r>>8 != 0xcc || g>>8 != 0x33 || b>>8 != 0x33 {
		t.Fatalf("element screenshot shows %x,%x,%x, not the badge", r>>8, g>>8, b>>8)
	}
	if _, err := tab.Screenshot(t.Context(), ScreenshotOptions{Ref: badge, FullPage: true}); err == nil || !strings.Contains(err.Error(), "full page") {
		t.Fatalf("a full-page element screenshot: %v", err)
	}
}

// A page taller than maxCaptureHeight is captured from its top down to that
// height, and the screenshot says it was cut.
func TestFullPageScreenshotsAreCut(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(`<!doctype html><title>Long</title><style>body{margin:0}</style><div style="height:20000px;background:linear-gradient(#fff,#33c)"></div>`))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	shot, err := tab.Screenshot(t.Context(), ScreenshotOptions{FullPage: true})
	if err != nil {
		t.Fatal(err)
	}
	if shot.Height != maxCaptureHeight || !shot.Cut || decode(t, shot.PNG).Bounds().Dy() != maxCaptureHeight {
		t.Fatalf("a 20000 px page's screenshot is %dx%d, cut %t", shot.Width, shot.Height, shot.Cut)
	}
}

// An element taller than the viewport is captured whole, not blank below the
// viewport, and a capture is bounded in area: a huge element or a page with
// wide overflow is cut, and says so.
func TestTallElementsAreCapturedWholeAndCapturesAreBounded(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(`<!doctype html><title>Tall</title><style>body{margin:0}</style>
<main aria-label="Long" style="display:block;width:600px;height:3000px;background:linear-gradient(#f00,#00f)"></main>
<section aria-label="Huge" style="display:block;width:300px;height:60000px;background:#0a0"></section>
<div style="width:9000px;height:10px"></div>`))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, tab)
	long, err := tab.Screenshot(t.Context(), ScreenshotOptions{Ref: refOf(t, snapshot, `main "Long"`)})
	if err != nil {
		t.Fatal(err)
	}
	img := decode(t, long.PNG)
	if long.Width != 600 || long.Height != 3000 || long.Cut {
		t.Fatalf("a 600x3000 element's screenshot is %+v", long)
	}
	if r, g, b, _ := img.At(300, 2900).RGBA(); r>>8 > 60 || b>>8 < 180 || g>>8 > 60 {
		t.Fatalf("the bottom of the element shows %x,%x,%x, not its blue end", r>>8, g>>8, b>>8)
	}
	huge, err := tab.Screenshot(t.Context(), ScreenshotOptions{Ref: refOf(t, snapshot, `region "Huge"`)})
	if err != nil {
		t.Fatal(err)
	}
	if !huge.Cut || huge.Width*huge.Height > maxCapturePixels || huge.Height > maxCaptureHeight {
		t.Fatalf("a 300x60000 element's screenshot is %dx%d, cut %t", huge.Width, huge.Height, huge.Cut)
	}
	full, err := tab.Screenshot(t.Context(), ScreenshotOptions{FullPage: true})
	if err != nil {
		t.Fatal(err)
	}
	if !full.Cut || full.Width > maxCaptureWidth || full.Width*full.Height > maxCapturePixels {
		t.Fatalf("a 9000 px wide page's screenshot is %dx%d, cut %t", full.Width, full.Height, full.Cut)
	}
}
