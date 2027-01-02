package agentbrowser

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"sync"
	"time"

	"kingdom/internal/browserinstall"
	"kingdom/internal/browserruntime"
)

// PageView is the page an agent has open, as a viewer sees it named.
type PageView struct {
	Address       string
	Title         string
	Width, Height int
}

// FrameView is one frame of an agent's page, encoded once for every viewer.
type FrameView struct {
	// JPEG is the frame's image, in base64.
	JPEG          string
	Width, Height int
}

// Pointer actions a viewer sees.
const (
	PointerClick = "click"
	PointerType  = "type"
	PointerPress = "press"
)

// PointerView is where an agent just acted on its page, for people watching:
// the element it clicked, typed into or pressed a key on.
type PointerView struct {
	Action string
	Box    browserruntime.Box
}

// Update is what changed on a watched page since the last Take.
type Update struct {
	Frame   *FrameView
	Page    *PageView
	Pointer *PointerView
	// Closed is set once the agent's page closed for good.
	Closed bool
}

// Viewer follows one agent's page for a person watching it: its page as it
// changes, frames of what it shows and where the agent acts. It holds only
// the newest of each, so a slow viewer misses frames and never falls behind.
type Viewer struct {
	changes chan struct{}

	mu      sync.Mutex
	pending Update

	stop func()
}

// Changes signals when there is something new to Take.
func (v *Viewer) Changes() <-chan struct{} { return v.changes }

// Take returns what changed since the last Take.
func (v *Viewer) Take() Update {
	v.mu.Lock()
	defer v.mu.Unlock()
	update := v.pending
	v.pending = Update{Closed: update.Closed}
	return update
}

// Close ends the viewing.
func (v *Viewer) Close() { v.stop() }

func (v *Viewer) post(update Update) {
	v.mu.Lock()
	if update.Frame != nil {
		v.pending.Frame = update.Frame
	}
	if update.Page != nil {
		v.pending.Page = update.Page
	}
	if update.Pointer != nil {
		v.pending.Pointer = update.Pointer
	}
	v.pending.Closed = v.pending.Closed || update.Closed
	v.mu.Unlock()
	select {
	case v.changes <- struct{}{}:
	default:
	}
}

// views are the people watching one agent's page. One supervisor goroutine,
// running while anyone watches, owns the page's screencast: it alone starts,
// switches and stops it, outside any lock, and waits for each to stop before
// the next starts, so casts never overlap on the tab. views' lock comes after
// the tab's call lock.
type views struct {
	mu      sync.Mutex
	viewers map[*Viewer]struct{}
	page    PageView
	// tab is the agent's open tab, as its last page call left it; a tab of a
	// browser that has since stopped is reopened for viewers.
	tab    *browserruntime.Tab
	closed bool
	// last is the newest frame of the cast running now, for a viewer who
	// joins it: a page that does not change sends no other.
	last *FrameView
	// wake tells the supervisor that the viewers or the tab changed; it is
	// nil while no supervisor runs.
	wake chan struct{}
}

func (w *views) wakeLocked() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// show records the agent's tab and its page after a page call. The caller
// holds the tab's call lock.
func (w *views) show(tab *browserruntime.Tab, page PageView) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.page != page {
		for viewer := range w.viewers {
			viewer.post(Update{Page: &page})
		}
	}
	w.tab, w.page = tab, page
	if w.wake != nil {
		w.wakeLocked()
	}
}

// point shows the people watching where the agent just acted.
func (w *views) point(pointer PointerView) {
	if pointer.Box.Empty() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for viewer := range w.viewers {
		viewer.post(Update{Pointer: &pointer})
	}
}

// close ends every viewing, for an owner whose attempt or turn ended.
func (w *views) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed, w.tab = true, nil
	for viewer := range w.viewers {
		viewer.post(Update{Closed: true})
	}
	if w.wake != nil {
		w.wakeLocked()
	}
}

// reopenTimeout bounds reopening a page for its viewers; an agent's call may
// wait behind it. reopenRetry is how soon a failed reopen is tried again.
const (
	reopenTimeout = 20 * time.Second
	reopenRetry   = 5 * time.Second
)

// supervise casts the agent's tab to its viewers until none is left. When
// the tab's browser stopped since the agent's last call, it reopens the page
// as the agent's next call would, because a person watching uses the
// browser too.
func (m *Manager) supervise(b *runBrowser, t *agentTab) {
	w := &t.views
	var (
		casting *browserruntime.Tab
		frames  <-chan browserruntime.Frame
		cancel  context.CancelFunc
	)
	stop := func() {
		if cancel == nil {
			return
		}
		cancel()
		// The screencast's channel closes once the browser was told to
		// stop, so the next one never overlaps it.
		for range frames {
		}
		casting, frames, cancel = nil, nil, nil
		w.mu.Lock()
		w.last = nil
		w.mu.Unlock()
	}
	for {
		w.mu.Lock()
		watched, tab, closed := len(w.viewers) > 0, w.tab, w.closed
		if !watched || closed {
			if casting == nil {
				// Only once its cast has stopped does the supervisor
				// leave, so a viewer who comes next starts the only one.
				w.wake = nil
				w.mu.Unlock()
				return
			}
			w.mu.Unlock()
			stop()
			continue
		}
		w.mu.Unlock()
		if tab != casting {
			stop()
		}
		if tab == nil {
			if tab = m.reopenFor(b, t); tab == nil {
				// Nothing to show until the agent's next call, a viewer's
				// next change, or another try.
				select {
				case <-w.wake:
				case <-time.After(reopenRetry):
				}
				continue
			}
		}
		if casting == nil {
			ctx, cast := context.WithCancel(context.Background())
			started, err := tab.Screencast(ctx)
			if err != nil {
				cast()
				// The tab's browser stopped since the agent's last call.
				w.forget(tab)
				continue
			}
			casting, frames, cancel = tab, started, cast
		}
		select {
		case <-w.wake:
		case frame, open := <-frames:
			if !open {
				// The tab closed on its own, as when its browser stopped.
				casting, frames, cancel = nil, nil, nil
				w.forget(tab)
				continue
			}
			view := &FrameView{JPEG: base64.StdEncoding.EncodeToString(frame.JPEG), Width: frame.Width, Height: frame.Height}
			w.mu.Lock()
			w.last = view
			for viewer := range w.viewers {
				viewer.post(Update{Frame: view})
			}
			w.mu.Unlock()
		}
	}
}

// forget lets go of a tab that is gone, unless a page call replaced it.
func (w *views) forget(tab *browserruntime.Tab) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tab == tab {
		w.tab = nil
	}
	w.last = nil
}

// reopenFor reopens the agent's page in a running browser for its viewers,
// waiting for a page call in progress to end first. It returns nil when the
// page is gone for good or cannot be reopened now.
func (m *Manager) reopenFor(b *runBrowser, t *agentTab) *browserruntime.Tab {
	ctx, cancel := context.WithTimeout(context.Background(), reopenTimeout)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.views.mu.Lock()
	tab, closed := t.views.tab, t.views.closed
	t.views.mu.Unlock()
	if closed || tab != nil {
		return tab
	}
	s, err := m.running(ctx, b)
	if err == nil {
		tab, _, err = t.current(ctx, s)
	}
	if err == nil {
		var page browserruntime.Page
		if page, err = tab.Page(ctx); err == nil {
			t.address = page.Address
			t.views.show(tab, PageView{Address: page.Address, Title: page.Title, Width: t.width, Height: t.height})
			return tab
		}
	}
	slog.Warn("reopening an agent's page for its viewers failed", "scope", b.scope, "error", err)
	return nil
}

// ErrNotOpen means the agent has no page open.
var ErrNotOpen = errors.New("this agent has no page open")

// Watch follows an owner's page in the run's browser for a person. It counts
// as using the browser, so a watched browser never stops for being idle, and
// a browser that stopped since the owner's last call starts again for the
// viewer.
func (m *Manager) Watch(runID string, owner Owner) (*Viewer, error) {
	m.mu.Lock()
	b := m.browsers[RunScope(runID)]
	if b != nil {
		b.begin()
	}
	m.mu.Unlock()
	if b == nil {
		return nil, ErrNotOpen
	}
	b.mu.Lock()
	t := b.tabs[owner]
	b.mu.Unlock()
	if t == nil {
		m.end(b)
		return nil, ErrNotOpen
	}
	viewer := &Viewer{changes: make(chan struct{}, 1)}
	w := &t.views
	w.mu.Lock()
	if w.closed || w.page.Address == "" {
		w.mu.Unlock()
		m.end(b)
		return nil, ErrNotOpen
	}
	if w.viewers == nil {
		w.viewers = map[*Viewer]struct{}{}
	}
	w.viewers[viewer] = struct{}{}
	// Posted under the lock, so a newer frame from the cast is never
	// overwritten by this one.
	page := w.page
	viewer.post(Update{Frame: w.last, Page: &page})
	supervise := w.wake == nil
	if supervise {
		w.wake = make(chan struct{}, 1)
	} else {
		w.wakeLocked()
	}
	w.mu.Unlock()
	if supervise {
		go m.supervise(b, t)
	}
	var once sync.Once
	viewer.stop = func() {
		once.Do(func() {
			w.mu.Lock()
			delete(w.viewers, viewer)
			if w.wake != nil {
				w.wakeLocked()
			}
			w.mu.Unlock()
			m.end(b)
		})
	}
	return viewer, nil
}

// Status is a run's browser as people see it: whether the browser can run,
// and the open pages of agents and the planner.
type Status struct {
	Install InstallState
	// Problem says why the browser could not be installed.
	Problem string
	// Fix is the command that installs what the browser lacks, when the
	// system's package manager is known.
	Fix   string
	Pages []AgentPage
}

// AgentPage is one owner's open page.
type AgentPage struct {
	Owner Owner
	Page  PageView
}

// Status is the run's browser as it is now, its pages in no particular
// order.
func (m *Manager) Status(runID string) Status {
	install, problem := m.cfg.Browsers.State()
	status := Status{Install: install, Pages: []AgentPage{}}
	if problem != nil {
		status.Problem = problem.Error()
		var missing *browserinstall.MissingLibrariesError
		if errors.As(problem, &missing) {
			status.Fix = missing.Command
		}
	}
	m.mu.Lock()
	b := m.browsers[RunScope(runID)]
	m.mu.Unlock()
	if b == nil {
		return status
	}
	b.mu.Lock()
	tabs := make(map[Owner]*agentTab, len(b.tabs))
	for owner, t := range b.tabs {
		tabs[owner] = t
	}
	b.mu.Unlock()
	for owner, t := range tabs {
		t.views.mu.Lock()
		page, closed := t.views.page, t.views.closed
		t.views.mu.Unlock()
		if page.Address != "" && !closed {
			status.Pages = append(status.Pages, AgentPage{Owner: owner, Page: page})
		}
	}
	return status
}
