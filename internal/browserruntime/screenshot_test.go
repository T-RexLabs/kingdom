package browserruntime

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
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

func decode(t *testing.T, data []byte, format ScreenshotFormat) image.Image {
	t.Helper()
	var img image.Image
	var err error
	switch format {
	case FormatPNG:
		img, err = png.Decode(bytes.NewReader(data))
	case FormatModelJPEG:
		img, err = jpeg.Decode(bytes.NewReader(data))
	}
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
	site := grantedSite(t, htmlHandler(screenshotPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	shoot := func(options ScreenshotOptions) image.Image {
		t.Helper()
		started := time.Now()
		data, err := tab.Screenshot(t.Context(), options)
		if err != nil {
			t.Fatal(err)
		}
		img := decode(t, data, options.Format)
		extension := map[ScreenshotFormat]string{FormatPNG: "png", FormatModelJPEG: "jpg"}[options.Format]
		name := fmt.Sprintf("%dx%d-full%v-ref%v.%s", img.Bounds().Dx(), img.Bounds().Dy(), options.FullPage, options.Ref != "", extension)
		t.Logf("%s: %d KB in %v", name, len(data)/1024, time.Since(started).Round(time.Millisecond))
		saveEvidence(t, name, data)
		return img
	}
	for _, size := range [][2]int{{1280, 800}, {390, 844}} {
		if err := tab.Resize(t.Context(), size[0], size[1]); err != nil {
			t.Fatal(err)
		}
		if got := shoot(ScreenshotOptions{Format: FormatPNG}).Bounds().Size(); got != image.Pt(size[0], size[1]) {
			t.Fatalf("viewport PNG at %v is %v", size, got)
		}
		if got := shoot(ScreenshotOptions{Format: FormatModelJPEG}).Bounds().Size(); got != image.Pt(size[0], size[1]) {
			t.Fatalf("model JPEG at %v is %v, want the viewport: it is under the model's limit", size, got)
		}
	}
	// A viewport wider than the model's limit is scaled down to it.
	if err := tab.Resize(t.Context(), 2400, 1200); err != nil {
		t.Fatal(err)
	}
	if got := shoot(ScreenshotOptions{Format: FormatModelJPEG}).Bounds().Size(); got != image.Pt(modelLongEdge, modelLongEdge/2) {
		t.Fatalf("model JPEG of a 2400x1200 viewport is %v", got)
	}
	if err := tab.Resize(t.Context(), 800, 600); err != nil {
		t.Fatal(err)
	}
	full := shoot(ScreenshotOptions{FullPage: true, Format: FormatPNG}).Bounds().Size()
	if full.X != 800 || full.Y < 3000 {
		t.Fatalf("full-page PNG is %v", full)
	}
	model := shoot(ScreenshotOptions{FullPage: true, Format: FormatModelJPEG}).Bounds().Size()
	if model.Y != modelLongEdge || model.X >= 800 {
		t.Fatalf("full-page model JPEG is %v, want a long edge of %d", model, modelLongEdge)
	}
	badge := refOf(t, snapshotOf(t, tab), `image "Badge"`)
	element := shoot(ScreenshotOptions{Ref: badge, Format: FormatPNG})
	if got := element.Bounds().Size(); got != image.Pt(300, 120) {
		t.Fatalf("element PNG is %v", got)
	}
	if r, g, b, _ := element.At(150, 60).RGBA(); r>>8 != 0xcc || g>>8 != 0x33 || b>>8 != 0x33 {
		t.Fatalf("element PNG shows %x,%x,%x, not the badge", r>>8, g>>8, b>>8)
	}
	if _, err := tab.Screenshot(t.Context(), ScreenshotOptions{Ref: badge, FullPage: true}); err == nil || !strings.Contains(err.Error(), "full page") {
		t.Fatalf("a full-page element screenshot: %v", err)
	}
}
