package browserruntime

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// Frame is one picture of what a tab shows.
type Frame struct {
	JPEG          []byte
	Width, Height int
}

// A screencast is for people watching an agent work: smooth enough to follow
// and small enough to send to every viewer.
const (
	screencastInterval  = time.Second / 12
	screencastQuality   = 60
	screencastMaxWidth  = 1280
	screencastMaxHeight = 800
)

// Screencast sends what the tab shows, as it changes, until ctx ends or the
// tab closes; the channel closes once the browser has been told to stop, so
// a caller that waits for it can start another screencast on the tab. Each
// frame is sent at once, and its acknowledgement waits until
// screencastInterval after the last one: the browser keeps only a couple of
// frames in flight, so the pace holds at about twelve a second and nothing
// queues. A frame the receiver has not taken yet is replaced by the newest.
func (t *Tab) Screencast(ctx context.Context) (<-chan Frame, error) {
	castCtx, cancel := context.WithCancel(t.ctx)
	stopWatching := context.AfterFunc(ctx, cancel)
	// The browser keeps at most a few frames unacknowledged, so this never
	// fills; every frame that arrives is acknowledged.
	arrived := make(chan *page.EventScreencastFrame, 8)
	// The listener runs in the loop that reads the tab's messages, so it
	// only hands the frame over.
	if err := chromedp.Listen(castCtx, func(ev any) {
		if frame, ok := ev.(*page.EventScreencastFrame); ok {
			select {
			case arrived <- frame:
			default:
			}
		}
	}); err != nil {
		stopWatching()
		cancel()
		return nil, err
	}
	target := chromedp.FromContext(t.ctx).Target
	quality := int64(screencastQuality)
	if _, err := cdp.Call(castCtx, target, page.StartScreencast, page.StartScreencastParams{
		Format: page.StartScreencastFormatJpeg, Quality: &quality, MaxWidth: screencastMaxWidth, MaxHeight: screencastMaxHeight,
	}); err != nil {
		stopWatching()
		cancel()
		return nil, fmt.Errorf("start the screencast: %w", err)
	}
	frames := make(chan Frame, 1)
	go func() {
		defer close(frames)
		defer stopWatching()
		defer cancel()
		defer func() {
			// The tab may be gone already; then there is nothing to stop.
			stopCtx, stop := context.WithTimeout(context.WithoutCancel(t.ctx), time.Second)
			defer stop()
			_, _ = cdp.Call(stopCtx, target, page.StopScreencast, cdp.Empty{})
		}()
		var acked time.Time
		for {
			select {
			case <-castCtx.Done():
				return
			case event := <-arrived:
				frame := Frame{JPEG: event.Data}
				// The browser scales a frame to fit the screencast's bounds,
				// so its size is the image's own.
				if size, err := jpeg.DecodeConfig(bytes.NewReader(event.Data)); err == nil {
					frame.Width, frame.Height = size.Width, size.Height
				}
				select {
				case frames <- frame:
				default:
					select {
					case <-frames:
					default:
					}
					frames <- frame
				}
				if wait := screencastInterval - time.Since(acked); wait > 0 {
					select {
					case <-time.After(wait):
					case <-castCtx.Done():
						return
					}
				}
				acked = time.Now()
				if _, err := cdp.Call(castCtx, target, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: event.SessionID}); err != nil {
					return
				}
			}
		}
	}()
	return frames, nil
}
