package browserruntime

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// ScreenshotFormat is what a screenshot is for.
type ScreenshotFormat int

const (
	// FormatPNG is lossless at the page's own size, for evidence.
	FormatPNG ScreenshotFormat = iota
	// FormatModelJPEG is a JPEG whose long edge is at most modelLongEdge
	// pixels: models scale larger images down anyway, so more pixels cost
	// tokens and show them nothing.
	FormatModelJPEG
)

const (
	modelLongEdge    = 1568
	modelJPEGQuality = 80
)

// ScreenshotOptions choose what a screenshot shows: the viewport, the whole
// page, or the element of a snapshot ref.
type ScreenshotOptions struct {
	FullPage bool
	Ref      string
	Format   ScreenshotFormat
}

// Screenshot captures the page.
func (t *Tab) Screenshot(ctx context.Context, options ScreenshotOptions) ([]byte, error) {
	if options.FullPage && options.Ref != "" {
		return nil, errors.New("a screenshot shows the full page or an element, not both")
	}
	return run(t, ctx, chromedp.Action[[]byte](func(ctx context.Context, target *chromedp.Target) ([]byte, error) {
		metrics, err := cdp.Call(ctx, target, page.GetLayoutMetrics, cdp.Empty{})
		if err != nil {
			return nil, fmt.Errorf("measure the page: %w", err)
		}
		visual := metrics.CSSVisualViewport
		clip := page.Viewport{X: visual.PageX, Y: visual.PageY, Width: visual.ClientWidth, Height: visual.ClientHeight}
		switch {
		case options.FullPage:
			clip = page.Viewport{Width: metrics.CSSContentSize.Width, Height: metrics.CSSContentSize.Height}
		case options.Ref != "":
			if clip, err = t.elementClip(ctx, target, options.Ref); err != nil {
				return nil, err
			}
		}
		clip.X, clip.Y = math.Round(clip.X), math.Round(clip.Y)
		clip.Width, clip.Height = math.Round(clip.Width), math.Round(clip.Height)
		if clip.Width < 1 || clip.Height < 1 {
			return nil, errors.New("there is nothing to capture: the area is empty")
		}
		clip.Scale = 1
		params := page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatPng, Clip: &clip, CaptureBeyondViewport: &options.FullPage}
		if options.Format == FormatModelJPEG {
			quality := int64(modelJPEGQuality)
			params.Format, params.Quality = page.CaptureScreenshotFormatJpeg, &quality
			clip.Scale = math.Min(1, modelLongEdge/math.Max(clip.Width, clip.Height))
		}
		shot, err := cdp.Call(ctx, target, page.CaptureScreenshot, params)
		if err != nil {
			return nil, fmt.Errorf("capture the page: %w", err)
		}
		return shot.Data, nil
	}))
}

// elementClip scrolls the element of ref into view and returns its box in
// page coordinates. The caller holds the tab's lock.
func (t *Tab) elementClip(ctx context.Context, target *chromedp.Target, ref string) (page.Viewport, error) {
	id, err := t.element(ctx, target, ref)
	if err != nil {
		return page.Viewport{}, err
	}
	if _, err := cdp.Call(ctx, target, dom.ScrollIntoViewIfNeeded, dom.ScrollIntoViewIfNeededParams{BackendNodeID: id}); err != nil {
		return page.Viewport{}, fmt.Errorf("scroll to %s: %w", ref, err)
	}
	quads, err := cdp.Call(ctx, target, dom.GetContentQuads, dom.GetContentQuadsParams{BackendNodeID: id})
	if err != nil || len(quads.Quads) == 0 || len(quads.Quads[0]) != 8 {
		return page.Viewport{}, fmt.Errorf("the element of %s is not visible", ref)
	}
	quad := quads.Quads[0]
	left, top := min(quad[0], quad[2], quad[4], quad[6]), min(quad[1], quad[3], quad[5], quad[7])
	right, bottom := max(quad[0], quad[2], quad[4], quad[6]), max(quad[1], quad[3], quad[5], quad[7])
	// The quad is in viewport coordinates, and a clip in page coordinates.
	metrics, err := cdp.Call(ctx, target, page.GetLayoutMetrics, cdp.Empty{})
	if err != nil {
		return page.Viewport{}, fmt.Errorf("measure the page: %w", err)
	}
	visual := metrics.CSSVisualViewport
	return page.Viewport{X: left + visual.PageX, Y: top + visual.PageY, Width: right - left, Height: bottom - top}, nil
}
