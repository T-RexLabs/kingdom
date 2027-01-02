package agentbrowser

import (
	"testing"

	"kingdom/internal/browserruntime"
)

// A viewer keeps only the newest frame, page and pointer, so one that falls
// behind skips them instead of queueing them.
func TestAViewerKeepsOnlyTheNewest(t *testing.T) {
	viewer := &Viewer{changes: make(chan struct{}, 1)}
	for i := range 3 {
		viewer.post(Update{Frame: &FrameView{Width: i + 1}})
	}
	viewer.post(Update{Page: &PageView{Address: "http://localhost:1/a"}})
	viewer.post(Update{Page: &PageView{Address: "http://localhost:1/b"}})
	viewer.post(Update{Pointer: &PointerView{Action: PointerClick, Box: browserruntime.Box{X: 1, Width: 2, Height: 2}}})
	viewer.post(Update{Pointer: &PointerView{Action: PointerType, Box: browserruntime.Box{X: 5, Width: 2, Height: 2}}})
	<-viewer.Changes()
	update := viewer.Take()
	if update.Frame == nil || update.Frame.Width != 3 || update.Page == nil || update.Page.Address != "http://localhost:1/b" || update.Pointer == nil || update.Pointer.Action != PointerType || update.Closed {
		t.Fatalf("took %+v", update)
	}
	if again := viewer.Take(); again.Frame != nil || again.Page != nil || again.Pointer != nil {
		t.Fatalf("took again %+v", again)
	}
	select {
	case <-viewer.Changes():
		t.Fatal("a change was signalled twice")
	default:
	}
}
