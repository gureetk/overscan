// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hls"
	"overscan.gureet.ca/internal/memtest"
)

// longWindow is window with as many segments before it as fill a playlist
// of 2 MiB, the most that the hub reads: a live playlist that lists about
// a million segments, of which only the last six are there.
func longWindow(load int) string {
	last := int64(100 + load)
	tail := segs("seg", "", last-5, last)
	head := fmt.Sprintf("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:%d\n", int64(load))
	n := (2<<20 - len(head) - len(strings.Join(tail, "\n")) - 16) / 2
	return head + strings.Repeat("a\n", n) + strings.Join(tail, "\n") + "\n"
}

// TestRelayOfALongPlaylist checks that the relay follows a live playlist
// of about a million segments from its live edge, and that loading it
// again and again takes little memory. Its segments are counted as the
// source serves them: they come too slowly for the hub to pass them on
// to the player within the test's time.
func TestRelayOfALongPlaylist(t *testing.T) {
	f := newFakeHLS(t, map[string]func(int) string{"/channel": longWindow})
	h := relayHarness(t, f, "/channel")
	// Every load leaves the playlist behind as garbage, here and in the
	// fake source: collect it often, so that the peak is what is kept.
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	peak := memtest.Peak(func() {
		resp := h.open(h.link(7, "channel"))
		for start := time.Now(); f.hitsOf("/seg/103.ts") == 0 && time.Since(start) < 10*time.Second; {
			time.Sleep(10 * time.Millisecond)
		}
		resp.Body.Close()
		h.waitIdle()
	})
	for n := int64(95); n <= 103; n++ {
		want := 1
		if n < 98 {
			want = 0
		}
		if got := f.hitsOf(fmt.Sprintf("/seg/%d.ts", n)); got != want {
			t.Errorf("segment %d fetched %d times, want %d", n, got, want)
		}
	}
	if f.hitsOf("/a") != 0 {
		t.Error("fetched a segment far from the live edge")
	}
	if peak > 32 {
		t.Errorf("took %.0f MiB", peak)
	}
}

// TestPlaylistWithTooManyAddresses checks that a playlist that lists more
// addresses than the hub keeps segments of is not passed on to a player,
// and that one with as many is.
func TestPlaylistWithTooManyAddresses(t *testing.T) {
	playlist := func(n int) func(int) string {
		return func(int) string {
			return "#EXTM3U\n#EXT-X-TARGETDURATION:2\n" + strings.Repeat("#EXTINF:2,\nseg.ts\n", n)
		}
	}
	f := newFakeHLS(t, map[string]func(int) string{
		"/within.m3u8":  playlist(hls.MaxSegments - 1),
		"/past.m3u8":    playlist(hls.MaxSegments),
		"/million.m3u8": longWindow,
	})
	// One more address, as a tag's: the key's.
	f.playlists["/within.m3u8"] = func(int) string {
		return strings.Replace(playlist(hls.MaxSegments-1)(0), "#EXTINF", `#EXT-X-KEY:METHOD=AES-128,URI="/key"`+"\n#EXTINF", 1)
	}
	f.playlists["/past.m3u8"] = func(int) string {
		return strings.Replace(playlist(hls.MaxSegments)(0), "#EXTINF", `#EXT-X-KEY:METHOD=AES-128,URI="/key"`+"\n#EXTINF", 1)
	}
	h := relayHarness(t, f, "/within.m3u8", "/past.m3u8", "/million.m3u8")

	resp := get(t, h.link(7, "within.m3u8"))
	if text := body(t, resp); resp.StatusCode != http.StatusOK || len(resourceLine.FindAllString(text, -1)) != hls.MaxSegments-1 {
		t.Errorf("within the limit: %s", resp.Status)
	}
	// The session lets its connection to the source go once idle.
	h.waitIdle()
	h.advance(idleTimeout + time.Second)
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	for _, name := range []string{"past.m3u8", "million.m3u8"} {
		var resp *http.Response
		peak := memtest.Peak(func() {
			resp = get(t, h.link(8, name))
			body(t, resp)
		})
		if resp.StatusCode != http.StatusBadGateway {
			t.Errorf("%s: %s", name, resp.Status)
		}
		if peak > 16 {
			t.Errorf("%s: took %.0f MiB", name, peak)
		}
		h.waitIdle()
	}
	if logs := h.logs.String(); !strings.Contains(logs, fmt.Sprintf(`msg="an HLS playlist lists too many addresses" channel=past.m3u8 source=main addresses=%d`, hls.MaxSegments+1)) {
		t.Errorf("logs: %s", logs)
	}
}
