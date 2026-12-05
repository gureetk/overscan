// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streamprofile"
)

// A player's HLS session whose screen ends while cutFeed, which lets go of
// the hub's lock to look at what to make, is making the feed of its
// profile's transcode leaves nothing behind, though another screen keeps
// the tuner alive: no feed, no ffmpeg and no buffer, which nothing would
// end before the tuner does.
func TestCutFeedOfAScreenThatEnded(t *testing.T) {
	ffmpeg := realFFmpeg(t)
	h, _ := cutHarness(t, 0, liveClipOf(t, ffmpeg, "640x360", 30, 50))
	h.hub.UseFFmpeg(ffmpeg, RepairSet)
	h.hub.UseEncoder(Encoder{H264: true})
	ctx := context.Background()
	st := h.hub.store
	if err := st.SetTranscodes(ctx, 1); err != nil {
		t.Fatal(err)
	}
	small, err := streamprofile.Check(streamprofile.Profile{Name: "small", MaxLines: 576, Quality: streamprofile.Low})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddTranscodeProfile(ctx, small); err != nil {
		t.Fatal(err)
	}

	// One player plays the channel as its source sends it.
	entry := h.entries["clip"]
	first := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.10", "VLC/3.0.21 LibVLC/3.0.21")
	master(t, get(t, h.front.URL+h.hub.CutLink(first, entry)))

	// The channel is set to a profile, and the next player's session is
	// to be transcoded, but ends as its feed is being made.
	if err := st.SetEntriesTranscode(ctx, entry.LineupID, []int64{entry.EntryID}, store.Transcode{Profile: "small"}); err != nil {
		t.Fatal(err)
	}
	if entry, err = st.PlayableEntry(ctx, entry.EntryID); err != nil {
		t.Fatal(err)
	}
	h.hub.mu.Lock()
	h.hub.cutFeedGap = func() {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		for _, s := range h.hub.sessions {
			if s.cut && s.profile.Transcodes() {
				h.hub.end(s, "the test")
			}
		}
	}
	h.hub.mu.Unlock()
	buffers := func() int {
		entries, err := os.ReadDir(h.hub.shiftDir)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	before := buffers()
	second := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.11", "TiviMate/5.1.6")
	resp := get(t, h.front.URL+h.hub.CutLink(second, entry))
	if text := body(t, resp); resp.StatusCode != http.StatusNotFound || !strings.Contains(text, "ended") {
		t.Errorf("the ended session's playlist: %s: %s", resp.Status, text)
	}

	h.hub.mu.Lock()
	var feeds int
	for _, s := range h.hub.sessions {
		if s.shared {
			feeds += len(s.feeds)
		}
	}
	h.hub.mu.Unlock()
	if feeds != 1 {
		t.Errorf("the tuner has %d feeds, want the first player's one", feeds)
	}
	if after := buffers(); after != before {
		t.Errorf("%d folders of buffers, want %d", after, before)
	}
	if logs := h.logs.String(); strings.Contains(logs, "transcoded once for its HLS players") {
		t.Errorf("a transcode started:\n%s", logs)
	}
}

// A player's first playlist, which waits for the channel's first segments,
// stops waiting when its session ends, rather than when the request does or
// after the longest wait, though another player keeps the tuner and its feed
// alive.
func TestCutReadyStopsWhenTheSessionEnds(t *testing.T) {
	h, _ := cutHarness(t, 0, nil)
	entry := h.entries["clip"]
	vlc := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.10", "VLC/3.0.21 LibVLC/3.0.21")
	tivi := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.11", "TiviMate/5.1.6")

	type answer struct {
		status int
		text   string
	}
	ask := func(player int64) chan answer {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.front.URL+h.hub.CutLink(player, entry), nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan answer, 1)
		go func() {
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				done <- answer{}
				return
			}
			done <- answer{resp.StatusCode, body(t, resp)}
		}()
		return done
	}
	first, second := ask(vlc), ask(tivi)
	// Both requests have their place, and wait for segments that the source
	// does not send.
	waitFor(t, "two requests that wait", func() bool {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		n := 0
		for _, s := range h.hub.sessions {
			if s.cut && s.streams > 0 {
				n++
			}
		}
		return n == 2
	})
	time.Sleep(50 * time.Millisecond)
	h.hub.StopPlayers(func(p Player) bool { return p.ID == tivi }, "the test")
	select {
	case a := <-second:
		if a.status != http.StatusNotFound || !strings.Contains(a.text, "ended") {
			t.Errorf("the playlist of a session that ended: %d: %s", a.status, a.text)
		}
	case <-time.After(5 * time.Second):
		t.Error("the playlist's request still waits after its session ended")
	}
	select {
	case a := <-first:
		t.Errorf("the other player's request ended too: %d: %s", a.status, a.text)
	default:
	}
}
