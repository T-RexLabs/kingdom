package preview

import (
	"context"
	"fmt"
	"time"
)

// viewerBuffer is how many events a slow viewer may fall behind before it
// misses lines. A status always reaches it, in place of older events.
const viewerBuffer = 256

// Subscribe makes the caller a viewer of the run's preview until it calls
// the returned function. A preview with no viewer pauses after the idle
// timeout. The channel closes when Kingdom stops.
func (m *Manager) Subscribe(runID string) (Status, <-chan Event, func(), error) {
	p, err := m.preview(runID)
	if err != nil {
		return Status{}, nil, nil, err
	}
	viewer := make(chan Event, viewerBuffer)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return Status{}, nil, nil, fmt.Errorf("Kingdom is shutting down")
	}
	p.viewers[viewer] = struct{}{}
	p.stopIdleLocked()
	status := p.statusLocked()
	p.mu.Unlock()
	unsubscribe := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.viewers[viewer]; !ok {
			return
		}
		delete(p.viewers, viewer)
		close(viewer)
		p.armIdleLocked(m)
	}
	return status, viewer, unsubscribe, nil
}

func (p *preview) line(text string) { p.publish(Event{Line: text}) }

// publish passes event to every viewer. A viewer that fell behind misses
// lines, but a status makes room for itself by dropping the oldest event,
// so the preview's last state is never lost. Only publish sends, under p.mu.
func (p *preview) publish(event Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if event.Status != nil {
		close(p.changed)
		p.changed = make(chan struct{})
	}
	for viewer := range p.viewers {
		select {
		case viewer <- event:
			continue
		default:
		}
		if event.Status == nil {
			continue
		}
		select {
		case <-viewer:
		default:
		}
		select {
		case viewer <- event:
		default:
		}
	}
}

// armIdleLocked starts the idle timer of a running server that no one
// views. An install is work in progress, not an idle server, so it never
// pauses. The caller holds p.mu.
func (p *preview) armIdleLocked(m *Manager) {
	if p.server == nil || len(p.viewers) > 0 || p.idle != nil {
		return
	}
	idle := &idleTimer{}
	idle.timer = time.AfterFunc(m.cfg.IdleTimeout, func() { m.pause(p, idle) })
	p.idle = idle
}

// touch counts a request to the preview's front as someone viewing it: the
// idle timeout starts again.
func (p *preview) touch(m *Manager) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.idle != nil {
		p.stopIdleLocked()
		p.armIdleLocked(m)
	}
}

// idleTimer is one arming of a preview's idle timer; its callback knows it
// by pointer.
type idleTimer struct{ timer *time.Timer }

func (p *preview) stopIdleLocked() {
	if p.idle != nil {
		p.idle.timer.Stop()
		p.idle = nil
	}
}

// pause stops a preview no one viewed for the idle timeout. A viewer who
// arrived meanwhile keeps it running, and a timer that a stop or restart
// replaced pauses nothing.
func (m *Manager) pause(p *preview, timer *idleTimer) {
	p.ops.Lock()
	defer p.ops.Unlock()
	p.mu.Lock()
	idle := p.idle == timer && len(p.viewers) == 0
	if idle {
		p.idle = nil
	}
	p.mu.Unlock()
	if !idle {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_ = m.stop(ctx, p, StatePaused, fmt.Sprintf("no one viewed it for %s", m.cfg.IdleTimeout))
}
