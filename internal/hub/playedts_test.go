// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"overscan.gureet.ca/internal/tsinfo/tstest"
)

// A channel counts as having played once its stream shows that it is
// MPEG-TS. A source's error page with a status of 200 is not a stream, and
// does not show again a channel that was hidden as failing (D138); a
// stream that starts part way through a packet is one.
func TestAChannelPlaysOnlyWhenItsStreamIsMPEGTS(t *testing.T) {
	m := tstest.New()
	for i := range 10 {
		m.Picture(int64(i)*tstest.Frame, tstest.Content(i, "played"))
	}
	stream := m.Bytes()
	mux := http.NewServeMux()
	mux.HandleFunc("/page/long", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><body>"+strings.Repeat("This account has no access to the channel. ", 100)+"</body></html>")
	})
	mux.HandleFunc("/page/short", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>No access.</html>")
	})
	mux.HandleFunc("/ts/late", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write(append([]byte("junk before the first packet"), stream...))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h := newHarnessWith(t, 3, srv.URL, []string{"/page/long", "/page/short", "/ts/late"})

	for _, name := range []string{"page/long", "page/short", "ts/late"} {
		resp := get(t, h.link(7, name))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %s", name, resp.Status)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	// The notes that the plays made are written.
	h.hub.notes.Wait()
	for name, played := range map[string]bool{"page/long": false, "page/short": false, "ts/late": true} {
		got, err := h.hub.store.HealthOf(t.Context(), h.entries[name].ChannelID)
		if err != nil {
			t.Fatal(err)
		}
		if played != !got.PlayedAt.IsZero() {
			t.Errorf("%s: played at %v, want played %v", name, got.PlayedAt, played)
		}
	}
	if logs := h.logs.String(); strings.Count(logs, "does not start as MPEG-TS") != 1 {
		t.Errorf("logs: %s", logs)
	}
}

// A source that sent an error page at one request and sends the stream at
// the next, for the link of one session, plays the channel at the next.
func TestAChannelPlaysWhenItsSourceAnswersBetterTheSecondTime(t *testing.T) {
	m := tstest.New()
	for i := range 10 {
		m.Picture(int64(i)*tstest.Frame, tstest.Content(i, "second"))
	}
	stream := m.Bytes()
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html><body>"+strings.Repeat("Busy, try again. ", 400)+"</body></html>")
			return
		}
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write(stream)
	}))
	t.Cleanup(srv.Close)
	h := newHarnessWith(t, 1, srv.URL, []string{"/flaky"})
	link := h.link(7, "flaky")
	for range 2 {
		resp := get(t, link)
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		h.waitIdle()
	}
	h.hub.notes.Wait()
	got, err := h.hub.store.HealthOf(t.Context(), h.entries["flaky"].ChannelID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PlayedAt.IsZero() {
		t.Errorf("the channel did not play at the second request, which sent the stream; the source was asked %d times", asked.Load())
	}
}
