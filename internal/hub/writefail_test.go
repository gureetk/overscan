// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// failingWriter is a response whose writes fail while its request lives, as a
// buffer's do when its disk is full.
type failingWriter struct {
	*httptest.ResponseRecorder
}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the buffer cannot be written") }

// A write that fails while ffmpeg's transcode goes well is not a failure of
// the graphics: the stream ends, with no second try in software, and the
// channel is not marked as one that the graphics cannot decode, which every
// player of it would have to bear until the next test of the graphics.
func TestAFailedWriteIsNotAFailureOfTheGraphics(t *testing.T) {
	g := newGPUHarness(t, "", intel)
	req := httptest.NewRequest(http.MethodGet, g.hub.Link(g.player, g.entries["program"]), nil)
	g.hub.ServeHTTP(failingWriter{httptest.NewRecorder()}, req)
	g.waitIdle()
	if runs := g.runs(); !slices.Equal(runs, []string{"decode"}) {
		t.Errorf("runs %v after a failed write, want one run on the graphics", runs)
	}
	// The channel is not marked: the next player gets the graphics again.
	if got := g.play(); got != markDecode+string(program()) {
		t.Errorf("the next player got %d bytes, starting %q", len(got), got[:min(len(got), 20)])
	}
	if runs := g.runs(); !slices.Equal(runs, []string{"decode"}) {
		t.Errorf("runs %v for the next player, want the graphics again", runs)
	}
}
