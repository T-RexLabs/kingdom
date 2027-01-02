package agentbrowser

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"kingdom/internal/browserruntime"
	"kingdom/internal/netaccess"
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
	owner Owner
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
		t = &agentTab{owner: owner, width: defaultWidth, height: defaultHeight}
		b.tabs[owner] = t
	}
	return t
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

// networkMark is where a page call starts: the browser it began in and the
// point in that browser's record. Hosts the tab asked for before the call are
// dropped, so they aren't charged to it.
type networkMark struct {
	session *session
	at      uint64
}

func (t *agentTab) networkMark() networkMark {
	if t.session == nil || t.tab == nil {
		return networkMark{}
	}
	t.tab.RequestedHosts()
	return networkMark{session: t.session, at: t.session.egress.mark()}
}

// networkSince is what the tab's page reached or was refused since mark. A
// call that started or restarted the browser reads all of the new one's.
func (t *agentTab) networkSince(mark networkMark) []netaccess.Visit {
	if t.session == nil || t.tab == nil {
		return nil
	}
	at := mark.at
	if mark.session != t.session {
		at = 0
	}
	return t.session.egress.visits(at, t.tab.RequestedHosts())
}

// errNoPage is a page call before the agent or the planner opened a page.
var errNoPage = errors.New("no page is open")

// noPage says how the owner opens a page: an agent with page_open, the
// planner with page_open for a web page or run_open for a run's.
func noPage(owner Owner) error {
	if owner.Kind == OwnerPlanner {
		return fmt.Errorf("%w: open a web page with page_open or a run's page with run_open first", errNoPage)
	}
	return fmt.Errorf("%w: open one with page_open first", errNoPage)
}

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
		return nil, false, noPage(t.owner)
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
