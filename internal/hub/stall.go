// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"net/http"
	"sync/atomic"
	"time"
)

// playerStall is how long a player may take nothing before the hub ends its
// request. A player that loses its power or its network sends no end of
// connection, so the hub's writes would block until the system gave up
// retransmitting, about a quarter of an hour, with the stream holding its
// source's connection and its account's place meanwhile (D172). A variable
// so that tests can shorten it.
var playerStall = time.Minute

// stallWriter gives each write to a player a deadline of the time that a
// player may take nothing, moved forward as the player takes what is
// written, so that a write that waits for longer fails and the request ends.
// It leaves a writer that cannot take deadlines, as in tests, as it is.
type stallWriter struct {
	http.ResponseWriter
	rc   *http.ResponseController
	wait time.Duration
	set  atomic.Int64 // when the deadline was last moved, in Unix nanoseconds
	off  atomic.Bool  // the writer takes no deadlines
}

func newStallWriter(w http.ResponseWriter, wait time.Duration) *stallWriter {
	return &stallWriter{ResponseWriter: w, rc: http.NewResponseController(w), wait: wait}
}

// extend moves the deadline forward, at most six times in the time that a
// player may take nothing.
func (s *stallWriter) extend() {
	if s.off.Load() {
		return
	}
	now := time.Now()
	if now.UnixNano()-s.set.Load() < int64(s.wait/6) {
		return
	}
	if err := s.rc.SetWriteDeadline(now.Add(s.wait)); err != nil {
		s.off.Store(true)
		return
	}
	s.set.Store(now.UnixNano())
}

func (s *stallWriter) Write(p []byte) (int, error) {
	s.extend()
	return s.ResponseWriter.Write(p)
}

func (s *stallWriter) Flush() { _ = s.rc.Flush() }

// Unwrap lets a ResponseController reach the writer underneath.
func (s *stallWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// done lifts the deadline once the request is served, so that it does not
// reach the next request of a connection that stays open.
func (s *stallWriter) done() {
	if s.set.Load() != 0 && !s.off.Load() {
		_ = s.rc.SetWriteDeadline(time.Time{})
	}
}
