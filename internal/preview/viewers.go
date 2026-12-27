package preview

import (
	"context"
	"fmt"
	"time"
)

// viewerBuffer is how many events a slow viewer may fall behind before it
// misses lines. Its next status shows the latest output.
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

func (p *preview) publish(event Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for viewer := range p.viewers {
		select {
		case viewer <- event:
		default:
		}
	}
}

// armIdleLocked starts the idle timer of a running preview that no one
// views. The caller holds p.mu.
func (p *preview) armIdleLocked(m *Manager) {
	if p.server == nil || len(p.viewers) > 0 || p.idle != nil {
		return
	}
	p.idle = time.AfterFunc(m.cfg.IdleTimeout, func() { m.pause(p) })
}

func (p *preview) stopIdleLocked() {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
}

// pause stops a preview no one viewed for the idle timeout. A viewer who
// arrived meanwhile keeps it running.
func (m *Manager) pause(p *preview) {
	p.ops.Lock()
	defer p.ops.Unlock()
	p.mu.Lock()
	idle := p.idle != nil && len(p.viewers) == 0
	p.idle = nil
	p.mu.Unlock()
	if !idle {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_ = m.stop(ctx, p, StatePaused, fmt.Sprintf("no one viewed it for %s", m.cfg.IdleTimeout))
}
