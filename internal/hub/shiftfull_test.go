// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// A buffer that cannot be written, as when the disk is full beyond what the
// buffer can free by dropping its own oldest file, says so in the log, once,
// with the channel, rather than leaving the tuner to ask its source again and
// again without a word (D92).
func TestABufferThatCannotBeWrittenSaysSo(t *testing.T) {
	h, u := shiftHarness(t, 1)
	// The box's request waits for the stream's first bytes.
	link := h.shiftLink(7, "tv/1")
	go func() {
		if resp, err := http.Get(link); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	var s *session
	waitFor(t, "the session", func() bool {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		for _, v := range h.hub.sessions {
			s = v
		}
		return s != nil && s.shift != nil
	})
	// The folder goes, so that the buffer cannot make its first file.
	if err := os.RemoveAll(s.shift.dir); err != nil {
		t.Fatal(err)
	}
	u.bursts <- tsBurst(1, 9)
	waitFor(t, "the log", func() bool { return strings.Contains(h.logs.String(), "a channel's buffer cannot be written") })
	// The tuner asks its source again, and the write fails again.
	u.bursts <- tsBurst(1, 9)
	waitFor(t, "the source to be asked again", func() bool { requests, _ := u.counts(); return requests >= 2 })
	time.Sleep(200 * time.Millisecond)
	logs := h.logs.String()
	if n := strings.Count(logs, "a channel's buffer cannot be written"); n != 1 {
		t.Errorf("%d lines about the buffer, want 1:\n%s", n, logs)
	}
	if !strings.Contains(logs, "channel=tv/1") {
		t.Errorf("the log does not name the channel:\n%s", logs)
	}
}
