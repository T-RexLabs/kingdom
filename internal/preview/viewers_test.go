package preview

import "testing"

// A viewer that fell behind misses lines but never the preview's status.
func TestPublishKeepsTheStatusForASlowViewer(t *testing.T) {
	viewer := make(chan Event, viewerBuffer)
	p := &preview{viewers: map[chan Event]struct{}{viewer: {}}}
	for range viewerBuffer + 10 {
		p.publish(Event{Line: "busy"})
	}
	crashed := Status{State: StateCrashed}
	p.publish(Event{Status: &crashed})
	var last Event
	for len(viewer) > 0 {
		last = <-viewer
	}
	if last.Status == nil || last.Status.State != StateCrashed {
		t.Fatalf("the viewer's last event is %+v, want the crash", last)
	}
}
