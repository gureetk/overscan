// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"errors"
	"testing"
)

// A request to a source that a session has not counted yet is not sent once
// the session has ended, so that a stream that replaces it, which waits only
// for the answers that are counted, never sees the source asked twice at a
// limit of one (D36, D164).
func TestNoRequestIsSentForAnEndedSession(t *testing.T) {
	u := newBurstUpstream(t)
	h := newHarnessWith(t, 1, u.srv.URL, []string{"/tv/1"})
	entry := h.entries["tv/1"]

	ended := &session{sourceID: entry.SourceID}
	h.hub.mu.Lock()
	ended.ended = true
	h.hub.mu.Unlock()
	if resp, err := h.hub.get(context.Background(), ended, u.srv.URL+"/tv/1"); !errors.Is(err, errEnded) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Errorf("a request for an ended session: %v, want errEnded", err)
	}
	if requests, _ := u.counts(); requests != 0 {
		t.Errorf("the source saw %d requests for an ended session, want 0", requests)
	}
	if n := ended.upstream.Load(); n != 0 {
		t.Errorf("the ended session counts %d answers open", n)
	}

	// So is a request for a film or an episode.
	if resp, err := h.hub.fetchFile(context.Background(), ended, u.srv.URL+"/tv/1", "", ""); !errors.Is(err, errEnded) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Errorf("a request for a film of an ended session: %v, want errEnded", err)
	}
	if requests, _ := u.counts(); requests != 0 || ended.upstream.Load() != 0 {
		t.Errorf("the source saw %d requests for an ended session's film, counted %d", requests, ended.upstream.Load())
	}

	// A session that is there is asked for as before, and counts its answer
	// until it is closed.
	live := &session{sourceID: entry.SourceID}
	u.bursts <- tsBurst(1, 1)
	resp, err := h.hub.get(context.Background(), live, u.srv.URL+"/tv/1")
	if err != nil {
		t.Fatal(err)
	}
	if n := live.upstream.Load(); n != 1 {
		t.Errorf("the session counts %d answers open, want 1", n)
	}
	resp.Body.Close()
	if n := live.upstream.Load(); n != 0 {
		t.Errorf("the session counts %d answers open after it closed, want 0", n)
	}
}
