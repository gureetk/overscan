// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The hub keeps the links that it gave players' HLS (D153) only up to a
// number, the oldest out first, and finds the ones that no longer hold
// without checking a signature, so that a player that asks for a link for
// each new user agent cannot make every other ask slow, while the hub's
// one lock is held.
func TestCutLinksAreCapped(t *testing.T) {
	h, _ := cutHarness(t, 0, []byte("clip"))
	entry := h.entries["clip"]
	n := maxCutLinks + 700

	var first, last string
	for i := 1; i <= n; i++ {
		link := h.hub.CutLink(int64(i), entry)
		if link == "" {
			t.Fatalf("no link for player %d", i)
		}
		if i == 1 {
			first = link
		}
		last = link
	}

	h.hub.mu.Lock()
	kept, ordered := len(h.hub.cutLinks), h.hub.cutOrder.Len()
	_, oldest := h.hub.cutLinks[playerEntry{1, entry.EntryID}]
	_, newest := h.hub.cutLinks[playerEntry{int64(n), entry.EntryID}]
	h.hub.mu.Unlock()
	if kept != maxCutLinks || ordered != kept {
		t.Errorf("the hub keeps %d links, in a list of %d, after %d asks, want %d", kept, ordered, n, maxCutLinks)
	}
	if oldest || !newest {
		t.Errorf("the oldest link is kept: %v; the newest: %v", oldest, newest)
	}
	// The oldest link's player is given a new one; the newest is the same.
	if again := h.hub.CutLink(1, entry); again == first || again == "" {
		t.Errorf("the first player's link after it was let go: %q, was %q", again, first)
	}
	if again := h.hub.CutLink(int64(n), entry); again != last {
		t.Errorf("the last player's link changed: %q, was %q", again, last)
	}
	// The link that was let go can still be held by its player, and starts
	// nothing: no stop of the players' HLS will find it any more.
	token := strings.TrimSuffix(strings.TrimPrefix(first, "/live/"), ".m3u8")
	c, ok := h.hub.verify(token)
	if !ok {
		t.Fatalf("the first link %q does not verify", first)
	}
	h.hub.mu.Lock()
	stopped := h.hub.wasStopped(c.nonce, h.hub.now())
	h.hub.mu.Unlock()
	if !stopped {
		t.Error("the link that was let go can still start a stream")
	}
}

// A link that no longer holds is let go by the first ask a second later,
// as is one that the hub stopped, but one whose session goes on is kept past
// its minute.
func TestCutLinksOfThePast(t *testing.T) {
	h, _ := cutHarness(t, 0, []byte("clip"))
	entry := h.entries["clip"]
	for i := int64(1); i <= 5; i++ {
		h.hub.CutLink(i, entry)
	}
	h.hub.mu.Lock()
	h.hub.stopCut(h.hub.cutLinks[playerEntry{2, entry.EntryID}].nonce)
	// Player 3 plays: a session with the link's nonce.
	playing := h.hub.cutLinks[playerEntry{3, entry.EntryID}].nonce
	h.hub.sessions[playing] = &session{}
	h.hub.mu.Unlock()
	// The harness ends the sessions that it finds; this one is not whole.
	t.Cleanup(func() {
		h.hub.mu.Lock()
		delete(h.hub.sessions, playing)
		h.hub.mu.Unlock()
	})

	h.advance(2 * time.Second)
	h.hub.CutLink(6, entry)
	held := func() (links []int64) {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		for k := range h.hub.cutLinks {
			links = append(links, k.player)
		}
		slices.Sort(links)
		if h.hub.cutOrder.Len() != len(links) {
			t.Errorf("%d links, in a list of %d", len(links), h.hub.cutOrder.Len())
		}
		return links
	}
	if got, want := held(), []int64{1, 3, 4, 5, 6}; !slices.Equal(got, want) {
		t.Errorf("after the stopped link: %v, want %v", got, want)
	}

	h.advance(2 * linkTTL)
	h.hub.CutLink(7, entry)
	if got, want := held(), []int64{3, 7}; !slices.Equal(got, want) {
		t.Errorf("after the minute: %v, want %v", got, want)
	}
}
