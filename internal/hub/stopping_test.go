// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
