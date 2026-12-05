// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countedUpstream serves an endless stream at any path, and counts the
// requests that are open at once. A request counts until its client has
// gone. One that comes while another is open waits a moment for that one
// to go first: a connection that its client has closed takes a moment to
// be seen as closed here, and is no connection at once with the next. One
// that its client gave up while it waited is no connection at all.
type countedUpstream struct {
	mu          sync.Mutex
	open, most  int
	asked       int
	settleTries int
}

func newCountedUpstream(t *testing.T) (*countedUpstream, *httptest.Server) {
	t.Helper()
	u := &countedUpstream{settleTries: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < u.settleTries; i++ {
			u.mu.Lock()
			open := u.open
			u.mu.Unlock()
			if open == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if r.Context().Err() != nil {
			return
		}
		u.mu.Lock()
		u.open++
		u.asked++
		u.most = max(u.most, u.open)
		u.mu.Unlock()
		var once sync.Once
		leave := func() {
			once.Do(func() {
				u.mu.Lock()
				u.open--
				u.mu.Unlock()
			})
		}
		defer leave()
		stop := context.AfterFunc(r.Context(), leave)
		defer stop()
		w.Header().Set("Content-Type", "video/mp2t")
		packet := bytes.Repeat([]byte{0x47}, 188)
		rc := http.NewResponseController(w)
		for {
			if _, err := w.Write(packet); err != nil {
				return
			}
			_ = rc.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}))
	t.Cleanup(srv.Close)
	return u, srv
}

func (u *countedUpstream) counts() (asked, open, most int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.asked, u.open, u.most
}

// ends reports whether a stream that a player holds ends soon, as it does
// when the hub ends its request.
func ends(resp *http.Response) bool {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(3 * time.Second):
		return false
	}
}

// running returns how many requests of the hub's sessions are in flight.
func (h *harness) running() int {
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	n := 0
	for _, s := range h.hub.sessions {
		n += s.streams
	}
	return n
}

// A live channel's link plays one stream at a time (D166): a request for
// it while it plays ends the request before, as a player's does that
// connects again before it has closed the connection that it had. So the
// link never has two connections to its source, whichever ending it is
// asked for with.
func TestLiveLinkPlaysOneStreamAtATime(t *testing.T) {
	u, src := newCountedUpstream(t)
	h := newHarnessWith(t, 1, src.URL, []string{"/a", "/b"})
	link := h.link(7, "a")
	if !strings.HasSuffix(link, ".ts") {
		t.Fatalf("link %s", link)
	}
	first := h.play(link)
	defer first.Body.Close()
	second := h.play(link)
	defer second.Body.Close()
	if !ends(first) {
		t.Error("the first request plays on beside the second")
	}
	// The same link asked for as a playlist is still the link: its source
	// answers with a stream, which plays in the turn too.
	third := h.play(strings.TrimSuffix(link, ".ts") + ".m3u8")
	defer third.Body.Close()
	if !ends(second) {
		t.Error("the second request plays on beside the third")
	}
	if _, err := io.ReadFull(third.Body, make([]byte, 188*4)); err != nil {
		t.Errorf("the newest request stopped: %v", err)
	}
	waitFor(t, "one request in flight", func() bool { return h.running() == 1 })
	if asked, open, most := u.counts(); asked != 3 || open != 1 || most != 1 {
		t.Errorf("the source that takes 1 stream was asked %d times, has %d open and had %d open at once; want 3, 1 and 1", asked, open, most)
	}
	if s := h.hub.Streams(); len(s) != 1 || !s[0].Playing {
		t.Errorf("streams %+v", s)
	}
	if n := strings.Count(h.logs.String(), `msg="a stream's link was asked for again while it played, so the request before it ended" channel=a source=main device=7`); n != 2 {
		t.Errorf("the log says %d times that a request ended for a newer one, want 2\n%s", n, h.logs)
	}
	// The link still holds its source's one connection, and no more.
	if resp := get(t, h.link(8, "b")); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("another device at the full source: %s", resp.Status)
	}
}

// Requests that come at the same moment for a link that plays nothing yet
// take turns as well: whichever opened the session, the source has one
// connection at a time, and one request plays in the end. The others end:
// one that had sent nothing yet is closed without an answer, as a film's
// request is that its player's next one ends (D64), and none is refused.
func TestLiveLinkAskedForAtOnce(t *testing.T) {
	u, src := newCountedUpstream(t)
	h := newHarnessWith(t, 1, src.URL, []string{"/a"})
	link := h.link(7, "a")
	const requests = 6
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var done sync.WaitGroup
	var statuses, read [requests]atomic.Int64
	var over [requests]atomic.Bool
	for i := range requests {
		done.Add(1)
		go func() {
			defer done.Done()
			defer over[i].Store(true)
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			statuses[i].Store(int64(resp.StatusCode))
			buf := make([]byte, 4096)
			for {
				n, err := resp.Body.Read(buf)
				read[i].Add(int64(n))
				if err != nil {
					return
				}
			}
		}()
	}
	// The request that is left plays: it has its source's stream.
	waitFor(t, "all but one request to end, and that one to play", func() bool {
		left, playing := 0, false
		for i := range requests {
			if !over[i].Load() {
				left++
				playing = read[i].Load() > 0
			}
		}
		return left == 1 && playing && h.running() == 1
	})
	if _, open, most := u.counts(); open != 1 || most != 1 {
		t.Errorf("the source that takes 1 stream has %d open and had %d open at once, want 1 and 1", open, most)
	}
	if s := h.hub.Streams(); len(s) != 1 || !s[0].Playing {
		t.Errorf("streams %+v", s)
	}
	cancel()
	done.Wait()
	for i := range requests {
		// A request that ended before it was answered has no status.
		if status := statuses[i].Load(); status != 0 && status != http.StatusOK {
			t.Errorf("request %d was answered %d", i, status)
		}
	}
}

// A link that plays from a buffer plays one request at a time too: a box's
// own timeshift buffer (D92), and a screen on a shared tuner (D93), where a
// second request would be a second viewer, and a second transcode, counted
// as one stream.
func TestBufferedLinkPlaysOneRequestAtATime(t *testing.T) {
	for name, c := range map[string]struct {
		harness func(*testing.T) (*harness, *burstUpstream)
		link    func(*harness) string
	}{
		"a box's timeshift buffer": {
			func(t *testing.T) (*harness, *burstUpstream) { return shiftHarness(t, 1) },
			func(h *harness) string { return h.shiftLink(7, "tv/1") },
		},
		"a screen on a shared tuner": {
			func(t *testing.T) (*harness, *burstUpstream) { return sharedHarness(t, 1, 0) },
			func(h *harness) string { return h.link(7, "tv/1") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, u := c.harness(t)
			link := c.link(h)
			u.bursts <- tsBurst(1, 9)
			first := get(t, link)
			if first.StatusCode != http.StatusOK {
				t.Fatalf("first: %s", first.Status)
			}
			defer first.Body.Close()
			readPackets(t, first.Body, 2)
			second := get(t, link)
			if second.StatusCode != http.StatusOK {
				t.Fatalf("second: %s", second.Status)
			}
			defer second.Body.Close()
			if !ends(first) {
				t.Error("the first request plays on beside the second")
			}
			u.bursts <- tsBurst(2, 9)
			if p := readPackets(t, second.Body, 2); p[0] != 0x47 {
				t.Errorf("the second request's packets %x", p[:8])
			}
			if n := h.running(); n != 1 {
				t.Errorf("%d requests in flight, want 1", n)
			}
			if requests, open := u.counts(); requests != 1 || open != 1 {
				t.Errorf("the source was asked %d times and has %d open, want 1 and 1", requests, open)
			}
		})
	}
}
