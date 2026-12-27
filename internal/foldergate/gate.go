// Package foldergate keeps work that installs a folder's dependencies apart
// from the agent commands that run there.
package foldergate

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
)

// Gates holds one gate per folder, by its resolved path. Agent
// commands share a folder's gate; a dependency install holds it alone, so
// neither sees the other's half-written packages. A waiting install goes
// before new commands, so it is never starved, and every wait ends with its
// context.
type Gates struct {
	mu      sync.Mutex
	folders map[string]*gate
}

type gate struct {
	shared    int
	held      bool
	holdQueue int
	// waiting counts the takers waiting on this gate, so it is never
	// forgotten under them.
	waiting int
	// changed closes when waiters should look again.
	changed chan struct{}
}

func New() *Gates { return &Gates{folders: map[string]*gate{}} }

// Share takes folder's gate beside other commands and returns its release.
func (g *Gates) Share(ctx context.Context, folder string) (func(), error) {
	return g.take(ctx, folder, false)
}

// Hold takes folder's gate alone and returns its release.
func (g *Gates) Hold(ctx context.Context, folder string) (func(), error) {
	return g.take(ctx, folder, true)
}

func (g *Gates) take(ctx context.Context, folder string, alone bool) (func(), error) {
	// One folder has one gate, whichever path names it.
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, fmt.Errorf("find the folder to gate: %w", err)
	}
	g.mu.Lock()
	entry := g.folders[folder]
	if entry == nil {
		entry = &gate{changed: make(chan struct{})}
		g.folders[folder] = entry
	}
	if alone {
		entry.holdQueue++
	}
	for {
		free := !entry.held && (alone && entry.shared == 0 || !alone && entry.holdQueue == 0)
		if free {
			if alone {
				entry.holdQueue--
				entry.held = true
			} else {
				entry.shared++
			}
			g.mu.Unlock()
			var once sync.Once
			return func() { once.Do(func() { g.release(folder, entry, alone) }) }, nil
		}
		changed := entry.changed
		entry.waiting++
		g.mu.Unlock()
		select {
		case <-changed:
			g.mu.Lock()
			entry.waiting--
		case <-ctx.Done():
			g.mu.Lock()
			entry.waiting--
			if alone {
				entry.holdQueue--
			}
			g.changedLocked(folder, entry)
			g.mu.Unlock()
			return nil, ctx.Err()
		}
	}
}

func (g *Gates) release(folder string, entry *gate, alone bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if alone {
		entry.held = false
	} else {
		entry.shared--
	}
	g.changedLocked(folder, entry)
}

// changedLocked wakes the folder's waiters and forgets an idle gate.
func (g *Gates) changedLocked(folder string, entry *gate) {
	close(entry.changed)
	entry.changed = make(chan struct{})
	if entry.shared == 0 && !entry.held && entry.holdQueue == 0 && entry.waiting == 0 && g.folders[folder] == entry {
		delete(g.folders, folder)
	}
}
