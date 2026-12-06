// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// sessionsOf counts the sessions that the hub keeps for a device.
func (h *harness) sessionsOf(device int64) int {
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	n := 0
	for _, s := range h.hub.sessions {
		if s.deviceID == device {
			n++
		}
	}
	return n
}

// A player of an output that reads a film in ranges, as players do at its
// start and at each seek, goes on with one session, which the hub keeps
// for six hours after it stops (D64), rather than leaving one for each
// request.
func TestAPlayersRequestsForAFilmShareASession(t *testing.T) {
	h := newItemHarness(t, 1)
	player := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.10", "Player/1")
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.hub.ServePlayerItem(w, r, player, h.film)
	}))
	t.Cleanup(front.Close)
	const asks = 20
	for i := range asks {
		resp := ask(t, http.MethodGet, front.URL+"/movie/1.mkv", fmt.Sprintf("bytes=%d-%d", i*1000, i*1000+999))
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("request %d: %s", i, resp.Status)
		}
	}
	h.advance(time.Hour)
	h.hub.mu.Lock()
	h.hub.sweep(h.hub.now())
	h.hub.mu.Unlock()
	if n := h.sessionsOf(player); n != 1 {
		t.Errorf("the hub keeps %d sessions of %d requests for one film, want 1", n, asks)
	}
	if n := len(h.hub.Streams()); n != 1 {
		t.Errorf("%d streams listed, want 1", n)
	}

	// Another film, and another player, each have a session of their own.
	other := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.11", "Player/2")
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.hub.ServePlayerItem(w, r, other, h.episode)
	}))
	t.Cleanup(second.Close)
	resp := ask(t, http.MethodGet, second.URL+"/episode/1.mp4", "bytes=0-99")
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if h.sessionsOf(other) != 1 || h.sessionsOf(player) != 1 {
		t.Errorf("sessions: %d and %d, want 1 each", h.sessionsOf(player), h.sessionsOf(other))
	}

	// After six hours without a request, the session goes, and a request
	// then makes a new one.
	h.advance(6*time.Hour + time.Minute)
	h.hub.mu.Lock()
	h.hub.sweep(h.hub.now())
	h.hub.mu.Unlock()
	if n := h.sessionsOf(player); n != 0 {
		t.Errorf("the hub keeps %d sessions six hours after the last request", n)
	}
	resp = ask(t, http.MethodGet, front.URL+"/movie/1.mkv", "bytes=0-99")
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || h.sessionsOf(player) != 1 {
		t.Errorf("a request after the session went: %s, %d sessions", resp.Status, h.sessionsOf(player))
	}
}

// A device that leaves stopped sessions of films, however it asks for
// them, keeps at most maxStoppedFiles of them, the oldest ending first.
func TestAStoppedSessionsOfADeviceAreCapped(t *testing.T) {
	h := newItemHarness(t, 1)
	const device = 7
	for i := range 2 * maxStoppedFiles {
		resp := ask(t, http.MethodGet, h.itemLink(device, h.film), fmt.Sprintf("bytes=%d-%d", i*100, i*100+99))
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("request %d: %s", i, resp.Status)
		}
		h.advance(time.Second)
	}
	if n := h.sessionsOf(device); n > maxStoppedFiles+1 {
		t.Errorf("the hub keeps %d sessions of one device, want %d at most", n, maxStoppedFiles+1)
	}
	// Another device is not touched.
	resp := ask(t, http.MethodGet, h.itemLink(8, h.film), "bytes=0-99")
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if n := h.sessionsOf(8); n != 1 {
		t.Errorf("another device has %d sessions, want 1", n)
	}
}

// The same goes for the sessions of past programmes, which an output's
// player asks for with a new link each time.
func TestAStoppedSessionsOfPastProgrammesAreCapped(t *testing.T) {
	h := newArchiveHarness(t, 1)
	const device = 7
	for range 2 * maxStoppedFiles {
		link, _ := h.link(device, "Alpha", airedAt, time.Hour)
		if resp := get(t, link); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s", resp.Status)
		} else {
			body(t, resp)
		}
	}
	h.hub.mu.Lock()
	n := 0
	for _, s := range h.hub.sessions {
		if s.deviceID == device {
			n++
		}
	}
	h.hub.mu.Unlock()
	if n > maxStoppedFiles+1 {
		t.Errorf("the hub keeps %d sessions of past programmes of one device, want %d at most", n, maxStoppedFiles+1)
	}
}

// queryResolver gives a title's own address with a query added, as a portal
// gives an address of its own for the reference that it was asked.
type queryResolver struct{}

func (queryResolver) Resolve(_ context.Context, _ int64, _, ref string) (Resolved, error) {
	return Resolved{Address: ref + "?p=1"}, nil
}

// A player's requests for a film of a source that resolves the film's
// reference go on with one session as well: the session is found by the
// reference that it was opened from, not by the address that it got.
func TestAPlayersRequestsForAResolvedFilmShareASession(t *testing.T) {
	h := newItemHarness(t, 1)
	h.hub.SetSources(map[int64]Source{h.film.SourceID: {Name: "main", MaxConnections: 1, Resolves: true}})
	h.hub.UseResolver(queryResolver{})
	player := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.10", "Player/1")
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.hub.ServePlayerItem(w, r, player, h.film)
	}))
	t.Cleanup(front.Close)
	for i := range 10 {
		resp := ask(t, http.MethodGet, front.URL+"/movie/1.mkv", fmt.Sprintf("bytes=%d-%d", i*1000, i*1000+999))
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("request %d: %s", i, resp.Status)
		}
	}
	if n := h.sessionsOf(player); n != 1 {
		t.Errorf("the hub keeps %d sessions of 10 requests for one film, want 1", n)
	}
}
