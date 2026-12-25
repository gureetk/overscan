// SPDX-License-Identifier: AGPL-3.0-or-later

// Package stall ends the requests of players that have stopped taking what
// they asked for (D172).
package stall

import (
	"net/http"
	"sync/atomic"
	"time"
)

// Wait is how long a player may take nothing before its request ends. A
// player that loses its power or its network sends no end of connection, so
// writes to it would block until the system gave up retransmitting, about a
// quarter of an hour, and the request would hold what it uses meanwhile:
// a stream its source's connection and its account's place.
const Wait = time.Minute

// pieceBytes is how much a Writer writes under one deadline, so that the
// deadline moves during a long write. A write that waits goes on only once
// the player has taken a good part of what the system holds for its
// connection, up to a megabyte or so, and not after each piece. A player
// that takes less than about 20 kB a second can so lose its request too.
const pieceBytes = 64 << 10

// Writer gives each write to a player a deadline of the time that a player
// may take nothing, moved forward as the player takes what is written, so
// that a write that waits for longer fails and the request ends. It leaves a
// writer that cannot take deadlines, as in tests, as it is.
type Writer struct {
	http.ResponseWriter
	rc   *http.ResponseController
	wait time.Duration
	set  atomic.Int64 // when the deadline was last moved, in Unix nanoseconds
	off  atomic.Bool  // the writer takes no deadlines
}

// New returns a writer to w whose player may take nothing for wait. Done has
// to follow once the request is served.
func New(w http.ResponseWriter, wait time.Duration) *Writer {
	return &Writer{ResponseWriter: w, rc: http.NewResponseController(w), wait: wait}
}

// extend moves the deadline forward, at most six times in the time that a
// player may take nothing.
func (s *Writer) extend() {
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

// Write writes p a piece at a time, so that a player has the time for each
// piece and not for all of p, which may be a whole playlist.
func (s *Writer) Write(p []byte) (int, error) {
	written := 0
	for {
		s.extend()
		n, err := s.ResponseWriter.Write(p[:min(len(p), pieceBytes)])
		written += n
		if p = p[n:]; err != nil || len(p) == 0 {
			return written, err
		}
	}
}

// Flush sends what is buffered.
func (s *Writer) Flush() { _ = s.rc.Flush() }

// Unwrap lets a ResponseController reach the writer underneath.
func (s *Writer) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Done lifts the deadline once the request is served, so that it does not
// reach the next request of a connection that stays open.
func (s *Writer) Done() {
	if s.set.Load() != 0 && !s.off.Load() {
		_ = s.rc.SetWriteDeadline(time.Time{})
	}
}
