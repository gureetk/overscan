// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"testing"

	"overscan.gureet.ca/internal/streamprofile"
)

// Every transcode counts against the most that the server may run at once,
// less one of the asking device's own, which a change of channel needs: it
// starts the next transcode before it has ended the one that it leaves
// (D73, D148, D169). A device with several streams, or players that count as
// one device, cannot take more than the number and one.
func TestADevicesOwnTranscodesCount(t *testing.T) {
	h := newHarness(t, 0)
	for _, kind := range []struct {
		name string
		take func(device int64, limit int) bool
		end  func(device int64)
	}{
		{"software", h.hub.takeEncode, h.hub.endEncode},
		{"graphics", h.hub.takeGPU, h.hub.endGPU},
	} {
		t.Run(kind.name, func(t *testing.T) {
			takes := func(device int64, limit, tries int) int {
				n := 0
				for range tries {
					if kind.take(device, limit) {
						n++
					}
				}
				return n
			}
			releaseAll := func(device int64, n int) {
				for range n {
					kind.end(device)
				}
			}

			// At most 1 at once: a device takes a second, for a change of
			// channel, and is refused a third; another is refused meanwhile.
			if got := takes(7, 1, 5); got != 2 {
				t.Errorf("with at most 1 at once, one device took %d transcodes, want 2", got)
			}
			if kind.take(8, 1) {
				t.Error("with at most 1 at once, another device took one while a device held two")
			}
			releaseAll(7, 2)

			// At most 3: a device takes four and is refused a fifth, and
			// another is refused while they run.
			if got := takes(7, 3, 8); got != 4 {
				t.Errorf("with at most 3 at once, one device took %d transcodes, want 4", got)
			}
			if kind.take(8, 3) {
				t.Error("with at most 3 at once, another device took one while a device held four")
			}
			releaseAll(7, 4)

			// At most 2, one each: either may still change channel.
			if !kind.take(7, 2) || !kind.take(8, 2) {
				t.Fatal("with at most 2 at once, two devices could not take one each")
			}
			if !kind.take(7, 2) {
				t.Error("with at most 2 at once and one each, a device could not change channel")
			}
			if kind.take(8, 2) {
				t.Error("with at most 2 at once, the other device changed channel beyond the number and one")
			}
			releaseAll(7, 2)
			releaseAll(8, 1)
		})
	}
	if len(h.hub.encodes) != 0 || len(h.hub.gpuEncodes) != 0 {
		t.Errorf("counts left: %v %v", h.hub.encodes, h.hub.gpuEncodes)
	}
}

// The look before a film's transcode asks what the take asks.
func TestRoomToEncodeCountsOwnTranscodes(t *testing.T) {
	h := newHarness(t, 0)
	if !h.hub.takeEncode(7, 1) || !h.hub.takeEncode(7, 1) {
		t.Fatal("a device cannot take a second transcode")
	}
	if n := h.hub.encodeLoad(7); n != 1 {
		t.Errorf("a device that holds two transcodes waits for %d, want 1", n)
	}
	if n := h.hub.encodeLoad(8); n != 2 {
		t.Errorf("another device waits for %d, want 2", n)
	}
	h.hub.endEncode(7)
	h.hub.endEncode(7)
	if !h.hub.takeGPU(7, 1) || !h.hub.takeGPU(7, 1) {
		t.Fatal("a device cannot take a second transcode on the graphics")
	}
	if n, m := h.hub.gpuLoad(7), h.hub.gpuLoad(8); n != 1 || m != 2 {
		t.Errorf("the graphics' load: %d for the device that holds two, %d for another, want 1 and 2", n, m)
	}
	h.hub.endGPU(7)
	h.hub.endGPU(7)
}

// roomToEncode, which a film's look at itself asks, counts as the take
// does: a device that holds two transcodes finds no room at 1.
func TestRoomToEncodeAsksWhatTheTakeAsks(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, 0)
	h.hub.UseEncoder(Encoder{H264: true})
	if err := h.hub.store.SetTranscodes(ctx, 1); err != nil {
		t.Fatal(err)
	}
	p := streamprofile.Profile{Name: "small", Made: true, Codec: streamprofile.H264, MaxLines: 576,
		Quality: streamprofile.Low, FrameRate: streamprofile.RateSource, Sound: streamprofile.SoundAAC}
	if !h.hub.roomToEncode(ctx, 7, p) {
		t.Fatal("no room with nothing transcoding")
	}
	if !h.hub.takeEncode(7, 1) {
		t.Fatal("a device cannot take its first transcode")
	}
	if !h.hub.roomToEncode(ctx, 7, p) {
		t.Error("no room for the device's change of title, one transcode in")
	}
	if h.hub.roomToEncode(ctx, 8, p) {
		t.Error("room for another device while the one place is taken")
	}
	if !h.hub.takeEncode(7, 1) {
		t.Fatal("a device cannot take a second transcode")
	}
	if h.hub.roomToEncode(ctx, 7, p) {
		t.Error("room for a third transcode of a device that holds two")
	}
	h.hub.endEncode(7)
	h.hub.endEncode(7)
}
