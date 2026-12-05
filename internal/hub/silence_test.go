// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func shortSilence(t *testing.T) {
	t.Helper()
	was := liveSilence
	liveSilence = time.Second
	t.Cleanup(func() { liveSilence = was })
}

// A live stream whose source stops sending, with its connection open, ends
// the request after a while: the player sees the stream stop, and the
// source's connection closes.
func TestSilentLiveSourceEndsTheRequest(t *testing.T) {
	shortSilence(t)
	u := newBurstUpstream(t)
	h := newHarnessWith(t, 1, u.srv.URL, []string{"/tv/1"})
	u.bursts <- tsBurst(1, 9)
	start := time.Now()
	// A request that does not end fails the test, rather than hang it.
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(h.link(7, "tv/1"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Errorf("the request did not end: %v", err)
	}
	if resp.StatusCode != http.StatusOK || len(got) != 10*tsPacket {
		t.Errorf("%s, %d bytes, want %d", resp.Status, len(got), 10*tsPacket)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the request took %v", took)
	}
	waitFor(t, "the source's connection to close", func() bool { _, open := u.counts(); return open == 0 })
	if !strings.Contains(h.logs.String(), "a stream's source sent nothing for a while") {
		t.Errorf("the log:\n%s", h.logs)
	}
}

// Under a box's buffer, a source that goes silent is asked again, as the
// tuner asks again once its request ends, however long a box's reads
// wait on the buffer's end (D92).
func TestSilentLiveSourceUnderABufferIsAskedAgain(t *testing.T) {
	shortSilence(t)
	h, u := shiftHarness(t, 1)
	link := h.shiftLink(7, "tv/1")
	u.bursts <- tsBurst(1, 9)
	resp := get(t, link)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s", resp.Status)
	}
	readPackets(t, resp.Body, 9)
	waitFor(t, "the source to be asked again", func() bool { requests, _ := u.counts(); return requests >= 2 })
	if requests, open := u.counts(); open > 1 {
		t.Errorf("%d requests, %d connections open to a source that allows one", requests, open)
	}
}
