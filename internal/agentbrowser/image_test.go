package agentbrowser

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func pngOf(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// The model sees a JPEG of the same capture, scaled so its long edge is at
// most modelLongEdge: models scale larger images down anyway, so more pixels
// only cost tokens.
func TestModelImageScalesTheCaptureDown(t *testing.T) {
	for _, test := range []struct{ width, height, wantWidth, wantHeight int }{
		{1280, 800, 1280, 800},
		{390, 844, 390, 844},
		{2400, 1200, modelLongEdge, modelLongEdge / 2},
		{800, 8000, 157, modelLongEdge},
	} {
		data, err := modelImage(pngOf(t, test.width, test.height))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%dx%d: not a JPEG: %v", test.width, test.height, err)
		}
		if got := img.Bounds().Size(); got != image.Pt(test.wantWidth, test.wantHeight) {
			t.Fatalf("%dx%d became %v, want %dx%d", test.width, test.height, got, test.wantWidth, test.wantHeight)
		}
	}
	if _, err := modelImage([]byte("not a png")); err == nil {
		t.Fatal("a broken capture became an image")
	}
}

// Shrinking averages the pixels each one covers.
func TestShrinkAveragesWhatEachPixelCovers(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := range 4 {
		for y := range 2 {
			if x%2 == 0 {
				src.Set(x, y, color.RGBA{A: 255})
			} else {
				src.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	got := shrink(src, 2, 1).At(0, 0).(color.RGBA)
	if got.R < 126 || got.R > 128 || got.A != 255 {
		t.Fatalf("a black and a white pixel average to %v", got)
	}
}
