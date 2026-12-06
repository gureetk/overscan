// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"os"
	"testing"
	"time"
)

// A buffer whose write waits for a slow disk holds its own lock, but not the
// hub's: ending a session that plays from it, and counting what holds a
// connection, which the hub does under its one lock, go on meanwhile, so
// that no stream's start, stop or count waits for the disk (D92).
func TestABufferThatWaitsForTheDiskDoesNotHoldTheHub(t *testing.T) {
	h, u := shiftHarness(t, 1)
	u.bursts <- tsBurst(1, 9)
	resp := get(t, h.shiftLink(7, "tv/1"))
	if resp.StatusCode != 200 {
		t.Fatalf("%s", resp.Status)
	}
	defer resp.Body.Close()
	readPackets(t, resp.Body, 2)

	h.hub.mu.Lock()
	var s *session
	for _, v := range h.hub.sessions {
		s = v
	}
	h.hub.mu.Unlock()
	if s == nil || s.shift == nil {
		t.Fatal("no session with a buffer")
	}
	dir := s.shift.dir

	// A write that waits for the disk holds the buffer's lock.
	s.shift.mu.Lock()
	released := false
	release := func() {
		if !released {
			released = true
			s.shift.mu.Unlock()
		}
	}
	t.Cleanup(release)
	done := make(chan bool, 1)
	go func() {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		// The tuner is asking the source, which the counts see without the
		// buffer's lock; a feed of HLS asks the buffer to keep more.
		tuning := s.shift.isTuning()
		s.shift.keepAtLeast(hlsKeep)
		h.hub.end(s, "the test")
		done <- tuning
	}()
	select {
	case tuning := <-done:
		if !tuning {
			t.Error("the buffer's tuner is not counted as asking the source")
		}
	case <-time.After(2 * time.Second):
		t.Error("the hub's lock waits for a buffer's write to the disk")
	}
	release()
	if got := s.shift.keeping(); got < hlsKeep {
		t.Errorf("the buffer keeps %v after keepAtLeast(%v)", got, hlsKeep)
	}
	// Once the disk answers, the buffer's files go.
	waitFor(t, "the buffer's files to go", func() bool { _, err := os.Stat(dir); return os.IsNotExist(err) })
}
