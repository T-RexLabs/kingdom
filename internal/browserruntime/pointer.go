package browserruntime

import (
	"context"
	"encoding/json"
	"math"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// Box is where an action took place on the page's viewport, in CSS pixels:
// the element it clicked, typed into or pressed a key on. An empty Box names
// no place, such as a key pressed with nothing focused.
type Box struct{ X, Y, Width, Height float64 }

// Empty reports a Box that covers nothing.
func (b Box) Empty() bool { return b.Width <= 0 || b.Height <= 0 }

// quadBox is the smallest Box around a quad of four points.
func quadBox(quad []float64) Box {
	left, top := math.Min(math.Min(quad[0], quad[2]), math.Min(quad[4], quad[6])), math.Min(math.Min(quad[1], quad[3]), math.Min(quad[5], quad[7]))
	right, bottom := math.Max(math.Max(quad[0], quad[2]), math.Max(quad[4], quad[6])), math.Max(math.Max(quad[1], quad[3]), math.Max(quad[5], quad[7]))
	return Box{X: left, Y: top, Width: right - left, Height: bottom - top}
}

// elementBox is the Box of an element's first visible part, or none when no
// part of it shows. The caller holds the tab's lock.
func elementBox(ctx context.Context, target *chromedp.Target, id cdp.BackendNodeID) Box {
	quads, err := cdp.Call(ctx, target, dom.GetContentQuads, dom.GetContentQuadsParams{BackendNodeID: id})
	if err != nil || len(quads.Quads) == 0 || len(quads.Quads[0]) != 8 {
		return Box{}
	}
	return quadBox(quads.Quads[0])
}

// focusedRect reads the focused element's place, unless the page itself has
// the focus.
const focusedRect = `(() => {
	const e = document.activeElement;
	if (!e || e === document.body || e === document.documentElement) return null;
	const r = e.getBoundingClientRect();
	return [r.x, r.y, r.width, r.height];
})()`

// focusedBox is the Box of the element that has the focus, or none. The
// caller holds the tab's lock.
func focusedBox(ctx context.Context, target *chromedp.Target) Box {
	byValue := true
	result, err := cdp.Call(ctx, target, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: focusedRect, ReturnByValue: &byValue})
	if err != nil || result.ExceptionDetails != nil || len(result.Result.Value) == 0 {
		return Box{}
	}
	var rect []float64
	if json.Unmarshal([]byte(result.Result.Value), &rect) != nil || len(rect) != 4 {
		return Box{}
	}
	return Box{X: rect[0], Y: rect[1], Width: rect[2], Height: rect[3]}
}
