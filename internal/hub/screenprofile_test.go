// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"

	"overscan.gureet.ca/internal/store"
)

// A screen that opens on a shared tuner for a player of one stream gets its
// profile under the hub's lock, as one for HLS does, since the Overview
// reads it under the lock. The test makes each new screen count a transcode
// at once, which the order of a real stream's own steps would have done
// later, and reads the Overview all the while: the race detector, which CI
// runs the tests with, finds a write without the lock.
func TestScreensOpenedOnASharedTunerWhileTheHubIsRead(t *testing.T) {
	h, u := sharedHarness(t, 0, 0)
	// The hub streams for no box that is not approved: the harness approves
	// 20, and the screens below are for boxes 100 to 249.
	for id := 21; id < 250; id++ {
		d, err := h.hub.store.ApproveDevice(context.Background(), fmt.Sprintf("00:1A:79:00:02:%02X", id), store.HouseholdAccount, "")
		if err != nil || d.ID != int64(id) {
			t.Fatalf("approving box %d: %v (got %d)", id, err, d.ID)
		}
	}
	u.bursts <- tsBurst(1, 9)
	first := get(t, h.link(7, "tv/1"))
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first: %s", first.Status)
	}
	defer first.Body.Close()
	readPackets(t, first.Body, 2)

	stop := make(chan struct{})
	var read sync.WaitGroup
	read.Add(1)
	go func() {
		defer read.Done()
		for {
			select {
			case <-stop:
				return
			default:
				h.hub.Streams()
			}
		}
	}()
	// Each screen counts a transcode as it opens.
	read.Add(1)
	go func() {
		defer read.Done()
		counted := map[*session]bool{}
		for {
			select {
			case <-stop:
				return
			default:
			}
			h.hub.mu.Lock()
			for _, s := range h.hub.sessions {
				if s.tuner != nil && !counted[s] {
					counted[s] = true
					s.encoding.Add(1)
				}
			}
			h.hub.mu.Unlock()
		}
	}()
	var opening sync.WaitGroup
	for i := range 150 {
		opening.Add(1)
		go func() {
			defer opening.Done()
			// Not get and readPackets, which end the test with t.Fatal,
			// which only the test's own goroutine may.
			resp, err := http.Get(h.link(int64(100+i), "tv/1"))
			if err != nil {
				t.Errorf("screen %d: %v", i, err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("screen %d: %s", i, resp.Status)
				return
			}
			if _, err := io.ReadFull(resp.Body, make([]byte, 2*tsPacket)); err != nil {
				t.Errorf("screen %d: %v", i, err)
			}
		}()
	}
	opening.Wait()
	close(stop)
	read.Wait()
}
