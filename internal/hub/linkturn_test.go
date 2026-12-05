// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// endless serves an endless stream.
func endless(w http.ResponseWriter, r *http.Request) {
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
}

// sourceCounter counts the hub's requests to its sources that are open at
// once: each from when the hub sends it until the hub closes its answer, or
// until it fails. It counts on the hub's side, so nothing has to wait for a
// source to see that a connection has closed.
type sourceCounter struct {
	next              http.RoundTripper
	asked, open, most atomic.Int32
}

// countSources makes h's hub ask its sources through a sourceCounter.
func countSources(h *harness) *sourceCounter {
	c := &sourceCounter{next: h.hub.client.Transport}
	if c.next == nil {
		c.next = http.DefaultTransport
	}
	client := *h.hub.client
	client.Transport = c
	h.hub.client = &client
	return c
}

func (c *sourceCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	c.asked.Add(1)
	open := c.open.Add(1)
	for most := c.most.Load(); open > most && !c.most.CompareAndSwap(most, open); most = c.most.Load() {
	}
	resp, err := c.next.RoundTrip(r)
	if err != nil {
		c.open.Add(-1)
		return nil, err
	}
	resp.Body = &countedBody{ReadCloser: resp.Body, closed: func() { c.open.Add(-1) }}
	return resp, nil
}

type countedBody struct {
	io.ReadCloser
	once   sync.Once
	closed func()
}

func (b *countedBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.closed)
	return err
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

// asking is a player's request for a link, read to its end by a goroutine.
type asking struct {
	status atomic.Int64 // 0 until it is answered
	read   atomic.Int64
	over   atomic.Bool
}

// askFor asks for link, and reads the answer until it ends or ctx does. It
// uses a connection of its own, so that a request that is closed without
// an answer is not made again.
func askFor(ctx context.Context, link string) *asking {
	a := &asking{}
	go func() {
		defer a.over.Store(true)
		transport := &http.Transport{DisableKeepAlives: true}
		defer transport.CloseIdleConnections()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		resp, err := (&http.Client{Transport: transport}).Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		a.status.Store(int64(resp.StatusCode))
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			a.read.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	return a
}

// A live channel's link plays one stream at a time (D166): a request for
// it while it plays ends the request before, as a player's does that
// connects again before it has closed the connection that it had. So the
// link never has two connections to its source, whichever ending it is
// asked for with.
func TestLiveLinkPlaysOneStreamAtATime(t *testing.T) {
	src := httptest.NewServer(http.HandlerFunc(endless))
	t.Cleanup(src.Close)
	h := newHarnessWith(t, 1, src.URL, []string{"/a", "/b"})
	c := countSources(h)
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
	if asked, open, most := c.asked.Load(), c.open.Load(), c.most.Load(); asked != 3 || open != 1 || most != 1 {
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
	src := httptest.NewServer(http.HandlerFunc(endless))
	t.Cleanup(src.Close)
	h := newHarnessWith(t, 1, src.URL, []string{"/a"})
	c := countSources(h)
	link := h.link(7, "a")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests [6]*asking
	for i := range requests {
		requests[i] = askFor(ctx, link)
	}
	// The request that is left plays: it has its source's stream.
	waitFor(t, "all but one request to end, and that one to play", func() bool {
		left, playing := 0, false
		for _, a := range requests {
			if !a.over.Load() {
				left++
				playing = a.read.Load() > 0
			}
		}
		return left == 1 && playing && h.running() == 1
	})
	if open, most := c.open.Load(), c.most.Load(); open != 1 || most != 1 {
		t.Errorf("the source that takes 1 stream has %d open and had %d open at once, want 1 and 1", open, most)
	}
	if s := h.hub.Streams(); len(s) != 1 || !s[0].Playing {
		t.Errorf("streams %+v", s)
	}
	for i, a := range requests {
		// A request that ended before it was answered has no status.
		if status := a.status.Load(); status != 0 && status != http.StatusOK {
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

// A request for the headers alone of a link that plays plays nothing: it
// ends nothing, and the source is not asked for the stream again (D166).
func TestHeadersOfALinkThatPlays(t *testing.T) {
	head := func(t *testing.T, link string) {
		t.Helper()
		resp, err := http.Head(link)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("the link's headers: %s", resp.Status)
		}
	}
	t.Run("a link on a connection of its own", func(t *testing.T) {
		src := httptest.NewServer(http.HandlerFunc(endless))
		t.Cleanup(src.Close)
		h := newHarnessWith(t, 1, src.URL, []string{"/a"})
		c := countSources(h)
		link := h.link(7, "a")
		first := h.play(link)
		defer first.Body.Close()
		head(t, link)
		// A request that ended would have at most what was on its way.
		if _, err := io.ReadFull(first.Body, make([]byte, 188*40)); err != nil {
			t.Errorf("the stream that played stopped: %v", err)
		}
		if asked, open := c.asked.Load(), c.open.Load(); asked != 1 || open != 1 {
			t.Errorf("the source was asked %d times and has %d open, want 1 and 1", asked, open)
		}
	})
	t.Run("a box's timeshift buffer", func(t *testing.T) {
		h, u := shiftHarness(t, 1)
		link := h.shiftLink(7, "tv/1")
		u.bursts <- tsBurst(1, 9)
		first := get(t, link)
		if first.StatusCode != http.StatusOK {
			t.Fatalf("first: %s", first.Status)
		}
		defer first.Body.Close()
		// The repeat filter passes a packet on once the next one comes,
		// so a burst's last packet waits for the next burst.
		readPackets(t, first.Body, 9)
		head(t, link)
		u.bursts <- tsBurst(2, 9)
		if p := readPackets(t, first.Body, 10); p[len(p)-1] != 2 {
			t.Errorf("the stream that played went on with %x", p[len(p)-8:])
		}
		if n := h.running(); n != 1 {
			t.Errorf("%d requests in flight, want 1", n)
		}
	})
}

// A link whose player has had nothing yet starts over when its source
// fails a request that goes on with it. Only the request that opens a
// session tries the channel's backups (D109), so a request that took its
// turn before the source had answered, or that came after its player gave
// the first one up, would leave the link with the stream that failed. The
// player's next request plays the backup.
func TestLinkStartsOverWhenItsSourceFailsBeforeItPlays(t *testing.T) {
	for name, givenUp := range map[string]bool{
		"asked for again while its first request waits":    false,
		"asked for again after its first request was left": true,
	} {
		t.Run(name, func(t *testing.T) {
			// The channel's own stream fails once the test says so.
			var asked atomic.Int32
			fail := make(chan struct{})
			mux := http.NewServeMux()
			mux.HandleFunc("/bad", func(w http.ResponseWriter, r *http.Request) {
				asked.Add(1)
				select {
				case <-r.Context().Done():
					return
				case <-fail:
				}
				http.Error(w, "gone", http.StatusNotFound)
			})
			mux.HandleFunc("/good", endless)
			src := httptest.NewServer(mux)
			t.Cleanup(src.Close)
			h := newHarnessWith(t, 1, src.URL, []string{"/bad", "/good"})
			h.backups("bad", "good")
			link := h.link(7, "bad")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			leave, left := context.WithCancel(ctx)
			defer left()
			first := askFor(leave, link)
			waitFor(t, "the first request to ask the source", func() bool { return asked.Load() == 1 })
			if givenUp {
				left()
				waitFor(t, "the first request to be over", func() bool { return first.over.Load() && h.running() == 0 })
			}
			second := askFor(ctx, link)
			waitFor(t, "the second request to ask the source", func() bool { return asked.Load() == 2 })
			close(fail)
			waitFor(t, "both requests to be over", func() bool { return first.over.Load() && second.over.Load() && h.running() == 0 })
			if status := first.status.Load(); status != 0 {
				t.Errorf("the first request was answered %d, want no answer", status)
			}
			if status := second.status.Load(); status != http.StatusBadGateway {
				t.Errorf("the second request was answered %d, want 502", status)
			}
			again := h.play(link)
			defer again.Body.Close()
			if n := asked.Load(); n != 2 {
				t.Errorf("the stream that failed was asked for %d times, want 2", n)
			}
			if s := h.hub.Streams(); len(s) != 1 || !s[0].Playing {
				t.Errorf("streams %+v", s)
			}
			for _, want := range []string{
				`reason="its source did not send it, so its link starts again"`,
				`msg="a channel plays from a backup" channel=bad source=main device=7`,
			} {
				if !strings.Contains(h.logs.String(), want) {
					t.Errorf("the log lacks %s\n%s", want, h.logs)
				}
			}
		})
	}
}

// onceResolver gives addresses that each play once, as a portal's links
// that lapse once played. Its first calls each wait at a gate.
type onceResolver struct {
	base  string
	calls atomic.Int32
	gates []chan struct{}
}

func (f *onceResolver) Resolve(ctx context.Context, _ int64, _, _ string) (Resolved, error) {
	n := int(f.calls.Add(1))
	if n <= len(f.gates) {
		select {
		case <-ctx.Done():
			return Resolved{}, ctx.Err()
		case <-f.gates[n-1]:
		}
	}
	return Resolved{Address: fmt.Sprintf("%s/once/%d", f.base, n)}, nil
}

// A request that finds its link's session opened a moment before, by
// another request for the link, goes on with it as a player that connects
// again does: on a source that gives an address for each connection, it
// asks for an address of its own, and does not play the one that the
// first request has used.
func TestLinkOpenedAMomentBeforeGetsItsOwnAddress(t *testing.T) {
	var mu sync.Mutex
	used := map[string]bool{}
	var lapsed atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/once/{n}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		was := used[r.PathValue("n")]
		used[r.PathValue("n")] = true
		mu.Unlock()
		if was {
			lapsed.Add(1)
			http.Error(w, "this link has lapsed", http.StatusForbidden)
			return
		}
		endless(w, r)
	})
	src := httptest.NewServer(mux)
	t.Cleanup(src.Close)
	h := newHarnessWith(t, 1, "ffrt http://localhost/ch", []string{"/1"})
	h.hub.SetSources(map[int64]Source{h.entries["1"].SourceID: {Name: "main", MaxConnections: 1, Resolves: true}})
	f := &onceResolver{base: src.URL, gates: []chan struct{}{make(chan struct{}), make(chan struct{})}}
	h.hub.UseResolver(f)
	c := countSources(h)
	link := h.link(7, "1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Both requests find no session, and ask for an address.
	first := askFor(ctx, link)
	waitFor(t, "the first request to ask for an address", func() bool { return f.calls.Load() == 1 })
	second := askFor(ctx, link)
	waitFor(t, "the second request to ask for an address", func() bool { return f.calls.Load() == 2 })
	// The first opens the session and plays; the second then finds it open.
	close(f.gates[0])
	waitFor(t, "the first request to play", func() bool { return first.read.Load() > 0 })
	close(f.gates[1])
	waitFor(t, "the second request to play in place of the first", func() bool {
		return first.over.Load() && second.read.Load() > 0 && h.running() == 1
	})
	if n := lapsed.Load(); n != 0 {
		t.Errorf("an address that had played was asked for again %d times", n)
	}
	if calls := f.calls.Load(); calls != 3 {
		t.Errorf("the source was asked for %d addresses, want 3", calls)
	}
	if open, most := c.open.Load(), c.most.Load(); open != 1 || most != 1 {
		t.Errorf("the source that takes 1 stream has %d open and had %d open at once, want 1 and 1", open, most)
	}
	if second.over.Load() || second.status.Load() != http.StatusOK {
		t.Errorf("the second request: over %v, answered %d", second.over.Load(), second.status.Load())
	}
}
