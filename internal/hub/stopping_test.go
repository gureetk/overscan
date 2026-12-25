// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// stoppedHub starts h's hub, stops it, and returns once Run has returned,
// as the server's HTTP side goes on serving the requests that are open.
func stoppedHub(t *testing.T, h *harness) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.hub.Run(ctx); close(done) }()
	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

// askSoon asks for url and returns what came, which it does not wait long
// for.
func askSoon(t *testing.T, url string) (int, string) {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body(t, resp)
}

// A request that comes after the hub has stopped waiting for its tuners
// opens nothing: a stream that opened then would have no one to end it and
// nothing that waits for it. The server answers that it is stopping.
func TestNothingStartsOnceTheHubStops(t *testing.T) {
	t.Run("a box's buffered channel", func(t *testing.T) {
		h, u := shiftHarness(t, 2)
		stoppedHub(t, h)
		code, text := askSoon(t, h.shiftLink(7, "tv/1"))
		if code != http.StatusServiceUnavailable {
			t.Errorf("answered %d %q, want 503", code, text)
		}
		if n, _ := u.counts(); n != 0 {
			t.Errorf("the source was asked %d times, want 0", n)
		}
		if n := len(h.hub.Streams()); n != 0 {
			t.Errorf("%d streams are open, want none", n)
		}
	})
	t.Run("a shared tuner", func(t *testing.T) {
		h, u := sharedHarness(t, 2, 0)
		stoppedHub(t, h)
		code, text := askSoon(t, h.link(7, "tv/1"))
		if code != http.StatusServiceUnavailable {
			t.Errorf("answered %d %q, want 503", code, text)
		}
		if n, _ := u.counts(); n != 0 {
			t.Errorf("the source was asked %d times, want 0", n)
		}
		if h.tunerOf("tv/1") != nil || len(h.hub.Streams()) != 0 {
			t.Error("a tuner or a stream is open")
		}
	})
	t.Run("a tuner that the gate refuses", func(t *testing.T) {
		// The hub stops between a stream's opening and its tuner's start.
		h, u := shiftHarness(t, 2)
		h.hub.tuners.Stop()
		code, text := askSoon(t, h.shiftLink(7, "tv/1"))
		if code != http.StatusServiceUnavailable {
			t.Errorf("answered %d %q, want 503", code, text)
		}
		if n, _ := u.counts(); n != 0 {
			t.Errorf("the source was asked %d times, want 0", n)
		}
	})
	t.Run("a source that resolves is not asked", func(t *testing.T) {
		h, f := newResolving(t, 2)
		h.hub.shiftDir = t.TempDir()
		h.hub.SetSources(map[int64]Source{h.entries["1"].SourceID: {Name: "main", MaxConnections: 2, Resolves: true}})
		stoppedHub(t, h)
		code, text := askSoon(t, h.link(7, "1"))
		if code != http.StatusServiceUnavailable {
			t.Errorf("answered %d %q, want 503", code, text)
		}
		if calls, _, _ := f.counts(); calls != 0 {
			t.Errorf("the source was asked for an address %d times, want 0", calls)
		}
	})
	t.Run("a plain stream", func(t *testing.T) {
		h, u := shiftHarness(t, 2)
		stoppedHub(t, h)
		code, text := askSoon(t, h.link(7, "tv/1"))
		if code != http.StatusServiceUnavailable {
			t.Errorf("answered %d %q, want 503", code, text)
		}
		if n, _ := u.counts(); n != 0 {
			t.Errorf("the source was asked %d times, want 0", n)
		}
	})
}

// A stream that someone watches ends when the hub stops, so that the server
// need not wait for it: the HTTP server stops once its open requests are
// done, or after ten seconds. A player that has stopped reading is no
// exception.
func TestStreamsEndOnceTheHubStops(t *testing.T) {
	// The source sends as fast as it is read, so that a write to the paused
	// player soon waits.
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		for data := bytes.Repeat([]byte{0x47}, 188*200); ; {
			if _, err := w.Write(data); err != nil {
				return
			}
		}
	}))
	defer src.Close()
	h := newHarnessWith(t, 2, src.URL, []string{"/one", "/two"})
	watched := h.play(h.link(7, "one"))
	defer watched.Body.Close()
	paused := h.play(h.link(8, "two"))
	defer paused.Body.Close()
	time.Sleep(300 * time.Millisecond)
	stoppedHub(t, h)
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, watched.Body)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream goes on after the hub stopped")
	}
	h.waitIdle()
	if n := len(h.hub.Streams()); n != 0 {
		t.Errorf("%d streams are open, want none", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.front.Config.Shutdown(ctx); err != nil {
		t.Errorf("the HTTP server still waits: %v", err)
	}
	if n := strings.Count(h.logs.String(), "the server stopped"); n != 2 {
		t.Errorf("the log says of %d streams that the server stopped, want 2:\n%s", n, h.logs.String())
	}
}

// stuckPlayer is the answer to a player that stops reading: a write waits
// until its deadline is moved to a time that has passed.
type stuckPlayer struct {
	header       http.Header
	stuck, freed chan struct{}
	once, twice  sync.Once
}

func (p *stuckPlayer) Header() http.Header { return p.header }
func (p *stuckPlayer) WriteHeader(int)     {}
func (p *stuckPlayer) Flush()              {}
func (p *stuckPlayer) Write([]byte) (int, error) {
	p.once.Do(func() { close(p.stuck) })
	<-p.freed
	return 0, os.ErrDeadlineExceeded
}
func (p *stuckPlayer) SetWriteDeadline(at time.Time) error {
	if !at.IsZero() && !at.After(time.Now()) {
		p.free()
	}
	return nil
}
func (p *stuckPlayer) free() { p.twice.Do(func() { close(p.freed) }) }

// A segment of HLS on its way to a player that has stopped reading ends when
// the hub stops too, one of the source's and one that the hub cuts itself.
func TestSegmentsEndOnceTheHubStops(t *testing.T) {
	ends := func(t *testing.T, h *harness, segment string) {
		t.Helper()
		p := &stuckPlayer{header: http.Header{}, stuck: make(chan struct{}), freed: make(chan struct{})}
		done := make(chan struct{})
		go func() {
			h.front.Config.Handler.ServeHTTP(p, httptest.NewRequest(http.MethodGet, segment, nil))
			close(done)
		}()
		select {
		case <-p.stuck:
		case <-time.After(10 * time.Second):
			t.Fatal("no segment comes")
		}
		stoppedHub(t, h)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			p.free()
			t.Error("the segment still waits for its player after the hub stopped")
		}
	}
	t.Run("the source's", func(t *testing.T) {
		src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/live.m3u8" {
				w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
				_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\nsegment.ts\n")
				return
			}
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(bytes.Repeat([]byte{0x47}, 188*2000))
		}))
		defer src.Close()
		h := newHarnessWith(t, 1, src.URL, []string{"/live.m3u8"})
		lines := strings.Split(strings.TrimSpace(body(t, get(t, h.link(7, "live.m3u8")))), "\n")
		ends(t, h, lines[len(lines)-1])
	})
	t.Run("the hub's own", func(t *testing.T) {
		h, _ := cutHarness(t, 1, liveClip(t, realFFmpeg(t), 30, 50))
		player := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.10", "VLC/3.0.21 LibVLC/3.0.21")
		uri, _ := master(t, get(t, h.front.URL+h.hub.CutLink(player, h.entries["clip"])))
		media := readMedia(t, body(t, get(t, h.front.URL+uri)))
		if len(media.names) == 0 {
			t.Fatal("no segments")
		}
		ends(t, h, strings.TrimSuffix(uri, "hls.m3u8")+media.names[0])
	})
}
