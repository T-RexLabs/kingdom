//go:build darwin || linux

package agentbrowser

import (
	"errors"
	"testing"
	"time"

	"kingdom/internal/core/agenttools"
)

// next waits for the viewer's next change.
func next(t *testing.T, viewer *Viewer) Update {
	t.Helper()
	select {
	case <-viewer.Changes():
		return viewer.Take()
	case <-time.After(10 * time.Second):
		t.Fatal("the viewer saw nothing")
		return Update{}
	}
}

// waitFrame waits until the viewer has a frame.
func waitFrame(t *testing.T, viewer *Viewer) *FrameView {
	t.Helper()
	for {
		if update := next(t, viewer); update.Frame != nil {
			return update.Frame
		}
	}
}

// A person watching an agent sees its page named, frames of what it shows,
// and the page it moves to; two people share one screencast.
func TestWatchingAnAgentShowsItsPageAndFrames(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	if _, err := f.manager.Watch("run_1", attempt("attempt_1")); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("watching an agent with no page: %v", err)
	}
	home := f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	first, err := f.manager.Watch("run_1", attempt("attempt_1"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := f.manager.Watch("run_1", attempt("attempt_1"))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	page := next(t, first).Page
	if page == nil || page.Address != f.app+"/" || page.Title != "Home" || page.Width != 1280 {
		t.Fatalf("page %+v", page)
	}
	if frame := waitFrame(t, first); frame.Width != 1280 || frame.JPEG == "" {
		t.Fatalf("frame %dx%d", frame.Width, frame.Height)
	}
	waitFrame(t, second)
	f.mustAct(t, "attempt_1", agenttools.PageClick, map[string]string{"ref": refOf(t, home, refOfLink)})
	// The click shows where it landed before the page it led to.
	var pointer *PointerView
	for {
		update := next(t, first)
		if update.Pointer != nil {
			pointer = update.Pointer
		}
		if page := update.Page; page != nil {
			if page.Address != f.app+"/about" || page.Title != "About" {
				t.Fatalf("page after the click %+v", page)
			}
			break
		}
	}
	if pointer == nil || pointer.Action != PointerClick || pointer.Box.Empty() {
		t.Fatalf("the click's pointer %+v", pointer)
	}
	// A click that fails shows nothing.
	if _, err := f.act(t, "attempt_1", agenttools.PageClick, map[string]string{"ref": "e999999"}); err == nil {
		t.Fatal("a click on a ref of no snapshot succeeded")
	}
	deadline := time.After(time.Second)
	for waiting := true; waiting; {
		select {
		case <-first.Changes():
			if update := first.Take(); update.Pointer != nil {
				t.Fatalf("a failed click showed a pointer %+v", update.Pointer)
			}
		case <-deadline:
			waiting = false
		}
	}
	status := f.manager.Status("run_1")
	if len(status.Pages) != 1 || status.Pages[0].Owner != attempt("attempt_1") || status.Pages[0].Page.Title != "About" {
		t.Fatalf("status %+v", status)
	}
}

// A watched browser never stops for being idle, and stops once no one
// watches.
func TestWatchingKeepsTheBrowserRunning(t *testing.T) {
	f := newBrowserFixture(t, 300*time.Millisecond)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	viewer, err := f.manager.Watch("run_1", attempt("attempt_1"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if f.openRecords(t) != 1 {
		t.Fatal("a watched browser stopped for being idle")
	}
	waitFrame(t, viewer)
	viewer.Close()
	f.waitClosed(t)
}

// When the agent's attempt ends, people watching it are told its page
// closed.
func TestWatchingEndsWhenTheAgentsAttemptEnds(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	viewer, err := f.manager.Watch("run_1", attempt("attempt_1"))
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	f.owners.finish(attempt("attempt_1"))
	if err := f.manager.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for {
		if next(t, viewer).Closed {
			break
		}
	}
	if status := f.manager.Status("run_1"); len(status.Pages) != 0 {
		t.Fatalf("a closed page is still listed: %+v", status.Pages)
	}
}

// Someone who stops watching and starts again at once gets frames: a cast
// that stops never stops the one after it. Leaving stops the cast.
func TestWatchingAgainAtOnceKeepsTheFramesComing(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	for range 10 {
		first, err := f.manager.Watch("run_1", attempt("attempt_1"))
		if err != nil {
			t.Fatal(err)
		}
		waitFrame(t, first)
		first.Close()
		again, err := f.manager.Watch("run_1", attempt("attempt_1"))
		if err != nil {
			t.Fatal(err)
		}
		waitFrame(t, again)
		again.Close()
	}
}

// Watching the page of an agent whose browser stopped for being idle reopens
// it, as the agent's next call would.
func TestWatchingReopensAPageWhoseBrowserStopped(t *testing.T) {
	f := newBrowserFixture(t, 300*time.Millisecond)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]string{"path": "/about"})
	f.waitClosed(t)
	viewer, err := f.manager.Watch("run_1", attempt("attempt_1"))
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	if frame := waitFrame(t, viewer); frame.Width != 1280 {
		t.Fatalf("frame %dx%d", frame.Width, frame.Height)
	}
	if f.openRecords(t) != 1 {
		t.Fatal("no browser runs for the viewer")
	}
}

// A browser that crashes while someone watches is started again, and the
// viewer sees the agent's page again: a session whose browser died is never
// handed out.
func TestWatchingRecoversFromABrowserCrash(t *testing.T) {
	f := newBrowserFixture(t, time.Hour)
	f.mustAct(t, "attempt_1", agenttools.PageOpen, map[string]any{})
	viewer, err := f.manager.Watch("run_1", attempt("attempt_1"))
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	waitFrame(t, viewer)
	f.manager.mu.Lock()
	b := f.manager.browsers[RunScope("run_1")]
	f.manager.mu.Unlock()
	b.mu.Lock()
	crashed := b.session
	b.mu.Unlock()
	if _, err := crashed.browser.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFrame(t, viewer)
	b.mu.Lock()
	now := b.session
	b.mu.Unlock()
	if now == nil || now == crashed {
		t.Fatal("the viewer's frame did not come from a new browser")
	}
}
