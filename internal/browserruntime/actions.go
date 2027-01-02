package browserruntime

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// ErrStaleRef reports a ref that no longer names an element on the page.
var ErrStaleRef = errors.New("the element of this ref is no longer on the page; take a new snapshot")

// Viewport sizes Resize accepts, in CSS pixels.
const (
	minViewport = 200
	maxViewport = 4096
)

// Click clicks the middle of the element that ref names, as a person would:
// the element scrolls into view and receives a real mouse click. It returns
// where the element was.
func (t *Tab) Click(ctx context.Context, ref string) (Box, error) {
	var box Box
	err := t.do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		id, err := t.element(ctx, target, ref)
		if err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, target, dom.ScrollIntoViewIfNeeded, dom.ScrollIntoViewIfNeededParams{BackendNodeID: id}); err != nil {
			return fmt.Errorf("scroll to %s: %w", ref, err)
		}
		box = elementBox(ctx, target, id)
		if box.Empty() {
			return fmt.Errorf("the element of %s is not visible", ref)
		}
		x, y := box.X+box.Width/2, box.Y+box.Height/2
		for _, event := range []input.DispatchMouseEventParams{
			{Type: input.DispatchMouseEventTypeMouseMoved, X: x, Y: y},
			{Type: input.DispatchMouseEventTypeMousePressed, X: x, Y: y, Button: input.MouseButtonLeft, Buttons: 1, ClickCount: 1},
			{Type: input.DispatchMouseEventTypeMouseReleased, X: x, Y: y, Button: input.MouseButtonLeft, ClickCount: 1},
		} {
			if _, err := cdp.Call(ctx, target, input.DispatchMouseEvent, event); err != nil {
				return err
			}
		}
		return nil
	}))
	return box, err
}

// selectContents selects what an element holds, so typed text replaces it.
const selectContents = `function () {
	if (typeof this.select === "function") { this.select(); return; }
	const range = document.createRange();
	range.selectNodeContents(this);
	const selection = getSelection();
	selection.removeAllRanges();
	selection.addRange(range);
}`

// Type replaces the text of the field that ref names with text, as a person
// who selects the field's contents and types would. With submit it then
// presses Enter. It returns where the field was.
func (t *Tab) Type(ctx context.Context, ref, text string, submit bool) (Box, error) {
	var box Box
	err := t.do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		id, err := t.element(ctx, target, ref)
		if err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, target, dom.Focus, dom.FocusParams{BackendNodeID: id}); err != nil {
			return fmt.Errorf("focus %s: %w", ref, err)
		}
		box = elementBox(ctx, target, id)
		if err := callOn(ctx, target, id, selectContents); err != nil {
			return fmt.Errorf("select the text of %s: %w", ref, err)
		}
		if _, err := cdp.Call(ctx, target, input.InsertText, input.InsertTextParams{Text: text}); err != nil {
			return fmt.Errorf("type into %s: %w", ref, err)
		}
		if submit {
			_, err = chromedp.KeyEvent(kb.Enter)(ctx, target)
		}
		return err
	}))
	return box, err
}

// keyNames maps the names of keys that type no character, such as "Enter",
// "Tab", "Escape" or "ArrowDown", to chromedp's runes for them.
var keyNames = func() map[string]rune {
	names := map[string]rune{}
	for r, key := range kb.Keys {
		if key.Text == "" || key.Key == "Enter" {
			names[key.Key] = r
		}
	}
	return names
}()

// Press presses one key on the focused element: a character such as "a", or
// a key name such as "Enter", "Tab", "Escape" or "ArrowDown". It returns
// where the focused element was once the key was pressed, or none.
func (t *Tab) Press(ctx context.Context, key string) (Box, error) {
	r, ok := keyNames[key]
	if !ok {
		first, size := utf8.DecodeRuneInString(key)
		if size == 0 || size != len(key) {
			return Box{}, fmt.Errorf("unknown key %q", key)
		}
		r = first
	}
	var box Box
	err := t.do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		if _, err := chromedp.KeyEvent(string(r))(ctx, target); err != nil {
			return err
		}
		box = focusedBox(ctx, target)
		return nil
	}))
	return box, err
}

// Resize sets the page's viewport, as a window of that size would.
func (t *Tab) Resize(ctx context.Context, width, height int) error {
	if width < minViewport || width > maxViewport || height < minViewport || height > maxViewport {
		return fmt.Errorf("the viewport must be %d to %d pixels wide and high", minViewport, maxViewport)
	}
	return t.do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width: int64(width), Height: int64(height), DeviceScaleFactor: 1,
		})
		return err
	}))
}

// element returns the DOM node that ref names. The ref must come from the
// tab's last snapshot, and its element must still be on the page. The caller
// holds the tab's lock.
func (t *Tab) element(ctx context.Context, target *chromedp.Target, ref string) (cdp.BackendNodeID, error) {
	digits, ok := strings.CutPrefix(ref, "e")
	number, err := strconv.ParseInt(digits, 10, 64)
	if !ok || err != nil || number <= 0 {
		return 0, fmt.Errorf("%q is not a snapshot ref such as e12", ref)
	}
	id := cdp.BackendNodeID(number)
	if !t.refs[id] {
		return 0, ErrStaleRef
	}
	err = callOn(ctx, target, id, `function () { if (!this.isConnected) throw new Error("detached") }`)
	var gone *cdproto.Error
	var thrown *exceptionError
	switch {
	case errors.As(err, &gone), errors.As(err, &thrown):
		// The browser no longer knows the node, or it left the page.
		return 0, ErrStaleRef
	case err != nil:
		return 0, fmt.Errorf("find the element of %s: %w", ref, err)
	}
	return id, nil
}

// exceptionError is an exception the function of callOn threw.
type exceptionError struct{ text string }

func (e *exceptionError) Error() string { return e.text }

// callOn calls a function on the element of a DOM node. It returns the
// protocol's *cdproto.Error when the browser does not know the node, and an
// *exceptionError when the function throws.
func callOn(ctx context.Context, target *chromedp.Target, id cdp.BackendNodeID, function string) error {
	node, err := cdp.Call(ctx, target, dom.ResolveNode, dom.ResolveNodeParams{BackendNodeID: id})
	if err != nil {
		return err
	}
	defer func() {
		_, _ = cdp.Call(ctx, target, cdpruntime.ReleaseObject, cdpruntime.ReleaseObjectParams{ObjectID: node.Object.ObjectID})
	}()
	result, err := cdp.Call(ctx, target, cdpruntime.CallFunctionOn, cdpruntime.CallFunctionOnParams{FunctionDeclaration: function, ObjectID: node.Object.ObjectID})
	if err != nil {
		return err
	}
	if result.ExceptionDetails != nil {
		return &exceptionError{text: result.ExceptionDetails.Text}
	}
	return nil
}
