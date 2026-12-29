package agentbrowser

import (
	"testing"

	"kingdom/internal/browserruntime"
)

// A viewer keeps only the newest frame and page, so one that falls behind
// skips frames instead of queueing them.
func TestAViewerKeepsOnlyTheNewest(t *testing.T) {
	viewer := &Viewer{changes: make(chan struct{}, 1)}
	for i := range 3 {
		viewer.post(&browserruntime.Frame{Width: i + 1}, nil, false)
	}
	viewer.post(nil, &PageView{Address: "http://localhost:1/a"}, false)
	viewer.post(nil, &PageView{Address: "http://localhost:1/b"}, false)
	<-viewer.Changes()
	frame, page, closed := viewer.Take()
	if frame == nil || frame.Width != 3 || page == nil || page.Address != "http://localhost:1/b" || closed {
		t.Fatalf("took %+v, %+v, %t", frame, page, closed)
	}
	if frame, page, _ := viewer.Take(); frame != nil || page != nil {
		t.Fatalf("took again %+v, %+v", frame, page)
	}
	select {
	case <-viewer.Changes():
		t.Fatal("a change was signalled twice")
	default:
	}
}
