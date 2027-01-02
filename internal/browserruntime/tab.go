package browserruntime

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// Tab is one page in a browser context of its own: tabs never share cookies,
// storage or cache. Its methods take turns, so one tab runs one action at a
// time.
type Tab struct {
	browser *Browser
	// ctx is the chromedp context of the tab. Canceling it closes the tab
	// and disposes of its browser context.
	ctx    context.Context
	cancel context.CancelFunc

	mu sync.Mutex
	// refs are the elements the last snapshot named. mu guards them.
	refs map[cdp.BackendNodeID]bool

	console  consoleLog
	requests requestLog
}

// NewTab opens an isolated tab. Downloads are denied in it, and its
// JavaScript dialogs are dismissed.
func (b *Browser) NewTab(ctx context.Context) (*Tab, error) {
	if b.stopped() {
		return nil, ErrStopped
	}
	tabCtx, cancel := chromedp.NewContext(b.root, chromedp.WithNewBrowserContext())
	t := &Tab{browser: b, ctx: tabCtx, cancel: cancel}
	// chromedp runs a tab's event loop on the context of the call that
	// attaches it, so the first call runs on the tab's own context. Ending
	// ctx meanwhile closes the tab.
	abandon := context.AfterFunc(ctx, cancel)
	err := chromedp.Do(tabCtx, chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
		_, err := chromedp.CallBrowser(ctx, cdpbrowser.SetDownloadBehavior, cdpbrowser.SetDownloadBehaviorParams{
			Behavior:         cdpbrowser.SetDownloadBehaviorBehaviorDeny,
			BrowserContextID: chromedp.FromContext(ctx).BrowserContextID,
		})
		return err
	}))
	if !abandon() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		if b.stopped() {
			return nil, ErrStopped
		}
		return nil, fmt.Errorf("open a tab: %w", err)
	}
	t.watch()
	t.watchRequests()
	return t, nil
}

// Close closes the tab and disposes of its browser context. It ends an
// action that is still running.
func (t *Tab) Close() error {
	if err := chromedp.Cancel(t.ctx); err != nil && !t.browser.stopped() {
		return fmt.Errorf("close the tab: %w", err)
	}
	return nil
}

// Navigate loads an http or https address and waits for the page to load.
// The browser's proxy decides which addresses it can reach.
func (t *Tab) Navigate(ctx context.Context, address string) error {
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("the address %q is not an http or https address", address)
	}
	err = t.do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		// The new page's elements need a new snapshot.
		t.refs = nil
		_, err := chromedp.Navigate(parsed.String())(ctx, target)
		return err
	}))
	if err != nil {
		return fmt.Errorf("open %s: %w", parsed.Redacted(), err)
	}
	return nil
}

// do runs an action in the attached tab, bounded by ctx as well as the
// tab's own life.
func (t *Tab) do(ctx context.Context, action chromedp.Action[chromedp.Void]) error {
	_, err := run(t, ctx, action)
	return err
}

// run runs an action in the tab and returns its result. A child of the tab's
// context bounds the action, so ending ctx never closes the tab.
func run[T any](t *Tab, ctx context.Context, action chromedp.Action[T]) (T, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	actionCtx, cancel := context.WithCancel(t.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	result, err := chromedp.Run(actionCtx, action)
	if err != nil && ctx.Err() != nil {
		return result, errors.Join(ctx.Err(), err)
	}
	if err != nil && t.browser.stopped() {
		return result, errors.Join(ErrStopped, err)
	}
	return result, err
}

// Page is where a tab is and what its page is called.
type Page struct {
	Address string
	Title   string
}

// Page returns the tab's address and title.
func (t *Tab) Page(ctx context.Context) (Page, error) {
	return run(t, ctx, chromedp.Action[Page](func(ctx context.Context, target *chromedp.Target) (Page, error) {
		history, err := cdp.Call(ctx, target, page.GetNavigationHistory, cdp.Empty{})
		if err != nil {
			return Page{}, fmt.Errorf("read the tab's address: %w", err)
		}
		if history.CurrentIndex < 0 || int(history.CurrentIndex) >= len(history.Entries) {
			return Page{}, errors.New("the tab has no page")
		}
		entry := history.Entries[history.CurrentIndex]
		return Page{Address: entry.URL, Title: entry.Title}, nil
	}))
}

// settleBound bounds how long Settle waits for a page to load.
const (
	settleBound = 5 * time.Second
	settlePoll  = 50 * time.Millisecond
)

// Settle waits, within settleBound, until the tab's page has loaded, so what
// an action such as a click set off is on the page: a navigation it started,
// or the next page's scripts. A page that keeps loading past the bound is
// left as it is; that is not an error.
func (t *Tab) Settle(ctx context.Context) error {
	deadline := time.Now().Add(settleBound)
	// A navigation a click starts begins a moment after the click.
	timer := time.NewTimer(settlePoll)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
		case <-ctx.Done():
			return ctx.Err()
		}
		state, err := run(t, ctx, chromedp.Evaluate[string](`document.readyState`))
		if t.browser.stopped() {
			return ErrStopped
		}
		// chromedp holds an evaluation until the tab's top frame has
		// loaded, so a navigation the action started is waited for here;
		// readyState then covers the page's own late loads. An evaluation
		// that fails as the next page replaces this one is still loading.
		if (err == nil && state == "complete") || time.Now().After(deadline) {
			return nil
		}
		timer.Reset(settlePoll)
	}
}
