package agentbrowser

import (
	"context"
	"errors"
	"sync"

	"kingdom/internal/browserruntime"
)

// PageView is the page an agent has open, as a viewer sees it named.
type PageView struct {
	Address       string
	Title         string
	Width, Height int
}

// Viewer follows one agent's page for a person watching it: its page as it
// changes and frames of what it shows. It holds only the newest of each, so a
// slow viewer misses frames and never falls behind.
type Viewer struct {
	changes chan struct{}

	mu     sync.Mutex
	frame  *browserruntime.Frame
	page   *PageView
	closed bool

	stop func()
}

// Changes signals when there is something new to Take.
func (v *Viewer) Changes() <-chan struct{} { return v.changes }

// Take returns what changed since the last Take: the newest frame, the page
// when it changed, and whether the agent's page closed for good.
func (v *Viewer) Take() (*browserruntime.Frame, *PageView, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	frame, page := v.frame, v.page
	v.frame, v.page = nil, nil
	return frame, page, v.closed
}

// Close ends the viewing.
func (v *Viewer) Close() { v.stop() }

func (v *Viewer) post(frame *browserruntime.Frame, page *PageView, closed bool) {
	v.mu.Lock()
	if frame != nil {
		v.frame = frame
	}
	if page != nil {
		v.page = page
	}
	v.closed = v.closed || closed
	v.mu.Unlock()
	select {
	case v.changes <- struct{}{}:
	default:
	}
}

// views are the viewers of one agent's page, and the screencast they share,
// which runs while anyone watches and follows the agent's tab when the
// browser restarts. Its lock comes after the tab's call lock.
type views struct {
	mu      sync.Mutex
	viewers map[*Viewer]struct{}
	page    PageView
	// tab is the agent's open tab, cast while viewers watch.
	tab     *browserruntime.Tab
	casting *browserruntime.Tab
	cancel  context.CancelFunc
	closed  bool
}

// show records the agent's tab and its page, and starts casting the tab when
// someone watches. The caller holds the tab's call lock.
func (w *views) show(tab *browserruntime.Tab, page PageView) {
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := w.page != page
	w.tab, w.page = tab, page
	if changed {
		for viewer := range w.viewers {
			viewer.post(nil, &page, false)
		}
	}
	w.castLocked()
}

// castLocked casts the agent's tab while anyone watches and it is open.
func (w *views) castLocked() {
	if len(w.viewers) == 0 || w.tab == nil || w.casting == w.tab {
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	frames, err := w.tab.Screencast(ctx)
	if err != nil {
		cancel()
		return
	}
	tab := w.tab
	w.casting, w.cancel = tab, cancel
	go func() {
		for frame := range frames {
			w.mu.Lock()
			for viewer := range w.viewers {
				viewer.post(&frame, nil, false)
			}
			w.mu.Unlock()
		}
		// The cast ends when no one watches, or when the tab closed on its
		// own, as when its browser stopped; only then is the tab gone, and
		// the agent's next call opens another.
		ended := ctx.Err() == nil
		w.mu.Lock()
		if w.casting == tab {
			w.casting, w.cancel = nil, nil
		}
		if ended && w.tab == tab {
			w.tab = nil
		}
		w.mu.Unlock()
		cancel()
	}()
}

// close ends every viewing, for an agent whose attempt ended.
func (w *views) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed, w.tab = true, nil
	if w.cancel != nil {
		w.cancel()
	}
	for viewer := range w.viewers {
		viewer.post(nil, nil, true)
	}
}

// ErrNotOpen means the agent has no page open in its run's browser.
var ErrNotOpen = errors.New("this agent has no page open")

// Watch follows an agent's page for a person. It counts as using the run's
// browser, so a watched browser never stops for being idle.
func (m *Manager) Watch(runID, attemptID string) (*Viewer, error) {
	m.mu.Lock()
	b := m.browsers[runID]
	m.mu.Unlock()
	if b == nil {
		return nil, ErrNotOpen
	}
	b.mu.Lock()
	t := b.tabs[attemptID]
	b.mu.Unlock()
	if t == nil {
		return nil, ErrNotOpen
	}
	viewer := &Viewer{changes: make(chan struct{}, 1)}
	w := &t.views
	w.mu.Lock()
	if w.closed || w.page.Address == "" {
		w.mu.Unlock()
		return nil, ErrNotOpen
	}
	if w.viewers == nil {
		w.viewers = map[*Viewer]struct{}{}
	}
	w.viewers[viewer] = struct{}{}
	page := w.page
	w.castLocked()
	w.mu.Unlock()
	b.begin()
	var once sync.Once
	viewer.stop = func() {
		once.Do(func() {
			w.mu.Lock()
			delete(w.viewers, viewer)
			if len(w.viewers) == 0 && w.cancel != nil {
				w.cancel()
				w.casting, w.cancel = nil, nil
			}
			w.mu.Unlock()
			m.end(b)
		})
	}
	viewer.post(nil, &page, false)
	return viewer, nil
}

// Status is a run's browser as people see it: whether the browser can run,
// and the agents' open pages.
type Status struct {
	Install InstallState
	// Problem says why the browser could not be installed.
	Problem string
	Pages   []AgentPage
}

// AgentPage is one agent's open page.
type AgentPage struct {
	AttemptID string
	Page      PageView
}

// Status is the run's browser as it is now, its agents' pages in no
// particular order.
func (m *Manager) Status(runID string) Status {
	install, problem := m.cfg.Browsers.State()
	status := Status{Install: install, Pages: []AgentPage{}}
	if problem != nil {
		status.Problem = problem.Error()
	}
	m.mu.Lock()
	b := m.browsers[runID]
	m.mu.Unlock()
	if b == nil {
		return status
	}
	b.mu.Lock()
	tabs := make(map[string]*agentTab, len(b.tabs))
	for attemptID, t := range b.tabs {
		tabs[attemptID] = t
	}
	b.mu.Unlock()
	for attemptID, t := range tabs {
		t.views.mu.Lock()
		page, closed := t.views.page, t.views.closed
		t.views.mu.Unlock()
		if page.Address != "" && !closed {
			status.Pages = append(status.Pages, AgentPage{AttemptID: attemptID, Page: page})
		}
	}
	return status
}
