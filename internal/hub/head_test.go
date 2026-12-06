// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// sessionCount returns how many sessions the hub keeps.
func (h *harness) sessionCount() int {
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	return len(h.hub.sessions)
}

// endAll ends every session, so that the test's servers can close.
func endAll(h *harness) {
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	for _, s := range h.hub.sessions {
		h.hub.end(s, "the test ended")
	}
}

// A request for the headers alone of a link plays nothing: it opens no
// session, asks no source and takes no turn, whether or not the link plays
// (D166). A player that asks for the headers and keeps its connection for
// the stream then leaves nothing running behind the request that it sent
// next.
func TestHeadersOfALinkAskNoSource(t *testing.T) {
	// head asks for link's headers on a connection that it keeps, as a
	// player does.
	head := func(t *testing.T, client *http.Client, link, contentType string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodHead, link, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != contentType {
			t.Errorf("the link's headers: %s, %q, want 200 and %q", resp.Status, resp.Header.Get("Content-Type"), contentType)
		}
	}
	// settled waits for the hub to hold no request of any source.
	settled := func(t *testing.T, c *sourceCounter) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for c.open.Load() != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if open := c.open.Load(); open != 0 {
			t.Errorf("the hub still holds %d requests of its sources", open)
		}
	}

	t.Run("a link on a connection of its own", func(t *testing.T) {
		src := httptest.NewServer(http.HandlerFunc(endless))
		t.Cleanup(src.Close)
		h := newHarnessWith(t, 1, src.URL, []string{"/a"})
		t.Cleanup(func() { endAll(h) })
		c := countSources(h)
		link := h.link(7, "a")
		transport := &http.Transport{}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport}
		head(t, client, link, "video/mp2t")
		if asked, n := c.asked.Load(), h.sessionCount(); asked != 0 || n != 0 {
			t.Errorf("the headers alone made the hub ask its source %d times and keep %d sessions, want none", asked, n)
		}
		// The stream that the same player asks for then plays.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		stream, err := client.Do(req)
		if err != nil {
			t.Fatalf("the stream asked for after the headers: %v", err)
		}
		if _, err := io.ReadFull(stream.Body, make([]byte, 188*4)); err != nil {
			t.Fatalf("the stream asked for after the headers: %v", err)
		}
		if asked := c.asked.Load(); asked != 1 {
			t.Errorf("the source was asked %d times for the stream, want 1", asked)
		}
		stream.Body.Close()
		settled(t, c)
	})

	t.Run("an HLS link", func(t *testing.T) {
		h := newHarness(t, 1)
		t.Cleanup(func() { endAll(h) })
		c := countSources(h)
		link := h.link(7, "hls/master.m3u8")
		head(t, http.DefaultClient, link, "application/vnd.apple.mpegurl")
		if asked, n := c.asked.Load(), h.sessionCount(); asked != 0 || n != 0 {
			t.Errorf("the headers alone made the hub ask its source %d times and keep %d sessions, want none", asked, n)
		}
	})

	t.Run("a player's HLS link", func(t *testing.T) {
		h, u := cutHarness(t, 1, nil)
		vlc := h.hub.Player(0, "xtream", "192.0.2.10", "VLC/3.0.21 LibVLC/3.0.21")
		link := h.front.URL + h.hub.CutLink(vlc, h.entries["clip"])
		head(t, http.DefaultClient, link, "application/vnd.apple.mpegurl")
		if requests, _ := u.counts(); requests != 0 || h.sessionCount() != 0 {
			t.Errorf("the headers alone made the hub ask its source %d times and keep %d sessions, want none", requests, h.sessionCount())
		}
	})

	t.Run("a box's timeshift buffer", func(t *testing.T) {
		h, u := shiftHarness(t, 1)
		link := h.shiftLink(7, "tv/1")
		transport := &http.Transport{}
		defer transport.CloseIdleConnections()
		req, _ := http.NewRequest(http.MethodHead, link, nil)
		resp, err := (&http.Client{Transport: transport}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("the link's headers: %s", resp.Status)
		}
		time.Sleep(100 * time.Millisecond)
		if requests, _ := u.counts(); requests != 0 || h.sessionCount() != 0 {
			t.Errorf("the headers alone made the hub ask its source %d times and keep %d sessions, want none", requests, h.sessionCount())
		}
	})

	t.Run("an output's address", func(t *testing.T) {
		src := httptest.NewServer(http.HandlerFunc(endless))
		t.Cleanup(src.Close)
		h := newHarnessWith(t, 1, src.URL, []string{"/a"})
		t.Cleanup(func() { endAll(h) })
		c := countSources(h)
		link := h.hub.Link(7, h.entries["a"])
		rec := httptest.NewRecorder()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		h.hub.ServeLink(rec, httptest.NewRequest(http.MethodHead, "/xtream/live/user/pass/1.ts", nil).WithContext(ctx), link)
		if rec.Code != http.StatusOK {
			t.Errorf("the headers: %d", rec.Code)
		}
		if asked, n := c.asked.Load(), h.sessionCount(); asked != 0 || n != 0 {
			t.Errorf("the headers alone made the hub ask its source %d times and keep %d sessions, want none", asked, n)
		}
	})

	t.Run("a past programme", func(t *testing.T) {
		h := newArchiveHarness(t, 1)
		t.Cleanup(func() {
			h.hub.mu.Lock()
			defer h.hub.mu.Unlock()
			for _, s := range h.hub.sessions {
				h.hub.end(s, "the test ended")
			}
		})
		link, _ := h.link(7, "Alpha", airedAt, time.Hour)
		resp, err := http.Head(link)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "video/mp2t" {
			t.Errorf("the link's headers: %s, %q", resp.Status, resp.Header.Get("Content-Type"))
		}
		if seen := h.up.seen(); len(seen) != 0 {
			t.Errorf("the headers alone made the hub ask the source: %v", seen)
		}
		h.hub.mu.Lock()
		n := len(h.hub.sessions)
		h.hub.mu.Unlock()
		if n != 0 {
			t.Errorf("the headers alone left %d sessions", n)
		}
	})
}

// The headers of a link that cannot play are refused as its stream is: a
// link whose minute has passed, and one that nothing signed.
func TestHeadersOfALinkThatCannotPlay(t *testing.T) {
	h := newHarness(t, 1)
	link := h.link(7, "live/1")
	h.advance(linkTTL + time.Second)
	resp, err := http.Head(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("the headers of an expired link: %s, want 403", resp.Status)
	}
	resp, err = http.Head(h.front.URL + "/live/x.ts")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("the headers of a link that nothing signed: %s, want 403", resp.Status)
	}
}
