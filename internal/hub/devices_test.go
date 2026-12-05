// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// A box that the administrator blocks, removes or moves to another account
// stops playing, whoever changed it, and the link that it holds starts
// nothing more: its streams are not counted against no account's limit.
func TestBoxesThatAreNoLongerApprovedStopPlaying(t *testing.T) {
	ctx := context.Background()
	const mac = "00:1A:79:00:00:01"
	for _, c := range []struct {
		name   string
		change func(t *testing.T, h *harness, other int64)
	}{
		{"blocked", func(t *testing.T, h *harness, _ int64) {
			if _, err := h.hub.store.BlockDevice(ctx, mac); err != nil {
				t.Fatal(err)
			}
		}},
		{"removed", func(t *testing.T, h *harness, _ int64) {
			if err := h.hub.store.RemoveDevice(ctx, mac); err != nil {
				t.Fatal(err)
			}
		}},
		{"moved", func(t *testing.T, h *harness, other int64) {
			if _, err := h.hub.store.SetDeviceAccount(ctx, mac, other); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, 0)
			sam, devs := h.accountDevices("Sam", 0, mac, "00:1A:79:00:00:02")
			other, _ := h.accountDevices("Alex", 0)
			first := h.play(h.link(devs[0], "live/1"))
			defer first.Body.Close()
			second := h.play(h.link(devs[1], "live/2"))
			defer second.Body.Close()
			if n := h.hub.AccountStreams(sam); n != 2 {
				t.Fatalf("Sam's boxes play %d streams, want 2", n)
			}
			// A link that the box got before, and had not opened yet.
			unused := h.link(devs[0], "live/2")

			c.change(t, h, other)
			// The hub is not told: its sweep finds out.
			h.hub.stopUnapproved(ctx)

			if !ends(first) {
				t.Errorf("the stream of the box that was %s plays on", c.name)
			}
			if n := h.hub.AccountStreams(sam); n != 1 {
				t.Errorf("Sam's account has %d streams after, want 1: the other box's", n)
			}
			// What the other box plays goes on.
			if streams := h.hub.Streams(); len(streams) != 1 || streams[0].DeviceID != devs[1] {
				t.Errorf("streams after: %+v, want the other box's alone", streams)
			}
			if c.name == "moved" {
				return // a box that moved gets links of its new account
			}
			resp := get(t, unused)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("the link that the box was holding, opened after it was %s: %s, want 403", c.name, resp.Status)
			}
			if n := h.running(); n != 1 {
				t.Errorf("%d requests run, want the other box's one", n)
			}
		})
	}
}

// The admin ends a box's streams at once, one box's only.
func TestStopDeviceEndsOneBoxsStreams(t *testing.T) {
	h := newHarness(t, 0)
	_, devs := h.accountDevices("Sam", 0, "00:1A:79:00:00:01", "00:1A:79:00:00:02")
	first := h.play(h.link(devs[0], "live/1"))
	defer first.Body.Close()
	second := h.play(h.link(devs[1], "live/2"))
	defer second.Body.Close()
	if n := h.hub.StopDevice(devs[0], "the device was blocked"); n != 1 {
		t.Errorf("StopDevice ended %d streams, want 1", n)
	}
	if !ends(first) {
		t.Error("the stopped box's stream plays on")
	}
	if streams := h.hub.Streams(); len(streams) != 1 || streams[0].DeviceID != devs[1] {
		t.Errorf("streams after: %+v, want the other box's alone", streams)
	}
	if n := h.hub.StopDevice(0, "x") + h.hub.StopDevice(PlayerBase, "x"); n != 0 {
		t.Errorf("StopDevice ended %d streams of the debug playlist and a player, want none", n)
	}
}

// A sweep leaves the streams of boxes that are approved alone.
func TestSweepLeavesApprovedBoxesAlone(t *testing.T) {
	h := newHarness(t, 0)
	_, devs := h.accountDevices("Sam", 0, "00:1A:79:00:00:01")
	resp := h.play(h.link(devs[0], "live/1"))
	defer resp.Body.Close()
	h.hub.stopUnapproved(context.Background())
	if streams := h.hub.Streams(); len(streams) != 1 {
		t.Errorf("streams after the sweep: %+v, want the box's", streams)
	}
}

// A box that moved to another account plays on what it started since: only
// what it started before, which counts against the account that it left,
// ends.
func TestMovedBoxKeepsWhatItStartedSinceItMoved(t *testing.T) {
	ctx := context.Background()
	const mac = "00:1A:79:00:00:01"
	h := newHarness(t, 0)
	sam, devs := h.accountDevices("Sam", 0, mac)
	alex, _ := h.accountDevices("Alex", 0)
	before := h.play(h.link(devs[0], "live/1"))
	defer before.Body.Close()
	if _, err := h.hub.store.SetDeviceAccount(ctx, mac, alex); err != nil {
		t.Fatal(err)
	}
	after := h.play(h.link(devs[0], "live/2"))
	defer after.Body.Close()
	if n, m := h.hub.AccountStreams(sam), h.hub.AccountStreams(alex); n != 1 || m != 1 {
		t.Fatalf("streams of Sam's account %d, of Alex's %d, want 1 and 1", n, m)
	}
	h.hub.stopUnapproved(ctx)
	if !ends(before) {
		t.Error("the stream that the box started before it moved plays on")
	}
	if n := h.hub.AccountStreams(alex); n != 1 {
		t.Errorf("Alex's account has %d streams after, want the one that the box started since", n)
	}
}

// The hub's sweep finds out that a box is not approved any more, with no
// call but its own.
func TestRunStopsABoxThatIsNotApproved(t *testing.T) {
	const mac = "00:1A:79:00:00:01"
	h := newHarness(t, 0)
	_, devs := h.accountDevices("Sam", 0, mac)
	resp := h.play(h.link(devs[0], "live/1"))
	defer resp.Body.Close()
	if _, err := h.hub.store.BlockDevice(context.Background(), mac); err != nil {
		t.Fatal(err)
	}
	h.hub.sweepEvery = 10 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.hub.Run(ctx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	waitFor(t, "the blocked box's stream to end", func() bool { return len(h.hub.Streams()) == 0 })
}
