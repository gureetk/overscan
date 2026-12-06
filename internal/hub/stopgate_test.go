// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"sync/atomic"
	"testing"
	"time"
)

// A gate runs what it is given until it is stopped, waits for what runs, and
// starts nothing after it is stopped, so that no start meets a wait that has
// begun.
func TestStopGate(t *testing.T) {
	var g stopGate
	release := make(chan struct{})
	var ran atomic.Int32
	if !g.Go(func() { <-release; ran.Add(1) }) {
		t.Fatal("an open gate ran nothing")
	}
	g.Stop()
	if g.Go(func() { ran.Add(10) }) {
		t.Error("a stopped gate ran something")
	}
	waited := make(chan struct{})
	go func() { g.Wait(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("Wait returned while something ran")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return once what ran had")
	}
	if n := ran.Load(); n != 1 {
		t.Errorf("ran %d, want 1: only what began before the stop", n)
	}
}
