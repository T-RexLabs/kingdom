package agentbrowser

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"kingdom/internal/browserruntime"
)

// The viewport a new tab starts with: a laptop's window.
const (
	defaultWidth  = 1280
	defaultHeight = 800
)

// agentTab is one owner's page: an attempt's or a planner turn's tab in a
// run's browser, which never shares cookies or storage with another's. It
// keeps its address and size across browser restarts, so a restarted browser
// reopens it.
type agentTab struct {
	// mu lets one of the agent's page calls use the tab at a time.
	mu sync.Mutex
	// tab is the open tab in session, the browser it was opened in; a tab
	// of an earlier session is gone.
	tab           *browserruntime.Tab
	session       *session
	address       string
	width, height int
	// views are the people watching the agent's page.
	views views
}

func (b *runBrowser) agentTab(owner Owner) *agentTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tabs[owner]
	if t == nil {
		t = &agentTab{width: defaultWidth, height: defaultHeight}
		b.tabs[owner] = t
	}
	return t
}

// lockTab returns the owner's tab, locked. A tab the sweep let go of while
// the call waited for it is never used, so no tab stays open outside the
// browser's map.
func (b *runBrowser) lockTab(owner Owner) *agentTab {
	for {
		t := b.agentTab(owner)
		t.mu.Lock()
		b.mu.Lock()
		current := b.tabs[owner] == t
		b.mu.Unlock()
		if current {
			return t
		}
		t.mu.Unlock()
	}
}

// release removes the owner's tab from the browser and closes it.
func (b *runBrowser) release(owner Owner) {
	b.mu.Lock()
	t := b.tabs[owner]
	delete(b.tabs, owner)
	b.mu.Unlock()
	if t != nil {
		t.close()
	}
}

// errNoPage is a page call before the agent opened a page.
var errNoPage = errors.New("no page is open: open one with page_open first")

// open returns the agent's tab in s, opening a new one if the agent has none
// there, sized as the agent last sized it. The caller holds t.mu.
func (t *agentTab) open(ctx context.Context, s *session) (*browserruntime.Tab, error) {
	if t.session == s && t.tab != nil {
		return t.tab, nil
	}
	tab, err := s.browser.NewTab(ctx)
	if err != nil {
		return nil, err
	}
	if err := tab.Resize(ctx, t.width, t.height); err != nil {
		_ = tab.Close()
		return nil, err
	}
	t.tab, t.session = tab, s
	return tab, nil
}

// current returns the agent's tab in s. A browser that restarted since the
// agent's last call reopens the agent's page, and reopened says so: refs of
// earlier snapshots no longer apply. The caller holds t.mu.
func (t *agentTab) current(ctx context.Context, s *session) (tab *browserruntime.Tab, reopened bool, err error) {
	if t.session == s && t.tab != nil {
		return t.tab, false, nil
	}
	if t.address == "" {
		return nil, false, errNoPage
	}
	tab, err = t.open(ctx, s)
	if err != nil {
		return nil, false, err
	}
	if err := tab.Navigate(ctx, t.address); err != nil {
		return nil, false, fmt.Errorf("reopen the page: %w", err)
	}
	return tab, true, nil
}

// close closes the agent's tab, if its browser still runs.
func (t *agentTab) close() {
	t.views.close()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tab != nil {
		_ = t.tab.Close()
	}
	t.tab, t.session = nil, nil
}
