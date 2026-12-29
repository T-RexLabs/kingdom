package browserruntime

import (
	"bytes"
	"context"
	"image/jpeg"
	"testing"
	"time"
)

// moving changes what it shows many times a second, so a screencast has a
// new frame to send whenever it may.
const moving = `<!doctype html><title>Moving</title><style>body{margin:0}</style>
<div id="box" style="width:200px;height:200px;background:#c33"></div>
<script>let n = 0; setInterval(() => { n++; document.getElementById("box").style.marginLeft = (n % 300) + "px" }, 10)</script>`

// A screencast sends JPEG frames of what the tab shows, never faster than
// about twelve a second, and ends when its context does.
func TestScreencastSendsPacedFramesUntilItEnds(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(moving))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	frames, err := tab.Screencast(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	deadline := time.After(2 * time.Second)
	started := time.Now()
	for done := false; !done; {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatal("the screencast ended early")
			}
			if count == 0 {
				img, err := jpeg.Decode(bytes.NewReader(frame.JPEG))
				if err != nil || img.Bounds().Dx() != frame.Width || frame.Width < 100 {
					t.Fatalf("frame %dx%d: %v", frame.Width, frame.Height, err)
				}
			}
			count++
		case <-deadline:
			done = true
		}
	}
	rate := float64(count) / time.Since(started).Seconds()
	t.Logf("%d frames in 2 s, %.1f a second", count, rate)
	if count < 6 || rate > 14 {
		t.Fatalf("%d frames at %.1f a second, want a few, at most about 12 a second", count, rate)
	}
	cancel()
	select {
	case _, ok := <-frames:
		for ok {
			_, ok = <-frames
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the screencast outlived its context")
	}
}
