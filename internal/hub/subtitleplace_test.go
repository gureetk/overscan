// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/subtitles"
)

// A track is read from a source's server only for a title that holds one of
// the source's places: the read counts as the session's own request, so
// that the source never sees more than its limit allows for, and a title
// that has stopped asks nothing of the source, however long its link lives.
func TestSubtitlesAreReadWithinTheSessionsPlace(t *testing.T) {
	var asked, counted atomic.Int32
	var played atomic.Pointer[session]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if s := played.Load(); s != nil {
			counted.Store(s.upstream.Load())
		}
		_, _ = io.WriteString(w, "WEBVTT\n\n00:00:05.000 --> 00:00:06.000\nFrom the server.\n")
	}))
	defer server.Close()
	h := newItemHarness(t, 1)
	subs := []subtitles.Track{
		{Language: "eng", Format: "vtt", URL: server.URL + "/one.vtt"},
		{Language: "fre", Format: "vtt", URL: server.URL + "/two.vtt"},
	}
	pb, err := h.hub.Prepare(context.Background(), 7, h.film, media.MAG322, subs)
	if err != nil || len(pb.Subtitles) != 2 {
		t.Fatalf("Prepare = %+v, %v", pb, err)
	}
	h.hub.mu.Lock()
	for _, s := range h.hub.sessions {
		played.Store(s)
	}
	h.hub.mu.Unlock()

	// While the title holds its place, the read is one of the session's requests.
	resp := get(t, h.front.URL+pb.Subtitles[0].Path)
	if body(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("a title that plays: status %s", resp.Status)
	}
	if n := counted.Load(); n != 1 {
		t.Errorf("the session counted %d requests to its source during the read, want 1", n)
	}
	if n := played.Load().upstream.Load(); n != 0 {
		t.Errorf("the session still counts %d requests after the read", n)
	}

	// Once it has stopped, another track is not asked for.
	h.advance(openingGrace + 1)
	before := asked.Load()
	resp = get(t, h.front.URL+pb.Subtitles[1].Path)
	if body(t, resp); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a title that has stopped: status %s, want 503", resp.Status)
	}
	if n := asked.Load(); n != before {
		t.Errorf("the source was asked %d times for a title that has stopped, want none", n-before)
	}
	// A track that was read before is still served.
	resp = get(t, h.front.URL+pb.Subtitles[0].Path)
	if body(t, resp); resp.StatusCode != http.StatusOK {
		t.Errorf("a track that was read: status %s", resp.Status)
	}
}
