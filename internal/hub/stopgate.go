// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import "sync"

// stopGate is a wait group that starts nothing once it is stopped, so that
// a start never meets a Wait that has begun (sync.WaitGroup's rule): the hub
// stops it, ends what runs, and waits.
type stopGate struct {
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
}

// Go runs f in a goroutine that Wait waits for, and reports whether it did:
// it does not once the gate is stopped.
func (g *stopGate) Go(f func()) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return false
	}
	g.wg.Go(f)
	return true
}

// Stop makes the gate start nothing more.
func (g *stopGate) Stop() {
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
}

// Wait waits for what Go started.
func (g *stopGate) Wait() { g.wg.Wait() }
