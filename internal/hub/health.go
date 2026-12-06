// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/mpegts"
	"overscan.gureet.ca/internal/streaminfo"
)

// Channel health, from what happens as people watch (D134, D138): the hub
// notes in the store when a channel's stream fails to start, when one
// starts, and what a stream holds as it passes through, read from its first
// megabytes. It never opens a channel to find out.

// noteTimeout bounds a note's write to the store.
const noteTimeout = 10 * time.Second

// note writes to the store in the background, so that a stream never waits
// for it; what fails is logged.
func (h *Hub) note(what string, write func(context.Context) error) {
	if h.store == nil {
		return
	}
	h.notes.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), noteTimeout)
		defer cancel()
		if err := write(ctx); err != nil {
			h.log.Warn("cannot note "+what, "error", err)
		}
	})
}

// noteFailed notes that a live channel's stream failed to start.
func (h *Hub) noteFailed(s *session) {
	if s.kind != kindEntry || s.channelID == 0 {
		return
	}
	id, at := s.channelID, h.now()
	h.note("that a channel failed to start", func(ctx context.Context) error {
		return h.store.NoteStreamFailed(ctx, id, at)
	})
}

// passed is told the data of a live channel's stream as it reaches its
// player: the first notes that the channel plays, once the stream shows
// that it is MPEG-TS, and the stream's details are read from it until they
// are known.
func (h *Hub) passed(s *session, b []byte) {
	if s.kind != kindEntry || s.channelID == 0 || len(b) == 0 {
		return
	}
	s.detMu.Lock()
	defer s.detMu.Unlock()
	h.sniffPlayed(s, b)
	if s.detected {
		return
	}
	if s.detector == nil {
		s.detector = streaminfo.New()
	}
	s.detector.Write(b)
	if !s.detector.Done() {
		return
	}
	s.detected = true
	d, ok := s.detector.Details()
	s.detector = nil
	if !ok {
		return
	}
	s.details.Store(&d)
	id, at := s.channelID, h.now()
	h.note("what a channel's stream holds", func(ctx context.Context) error {
		return h.store.NoteStreamDetails(ctx, id, d, at)
	})
}

// newStream readies s for a stream that starts: what an earlier one of the
// session showed of whether it is MPEG-TS does not decide this one, which a
// source may answer better the next time.
func (s *session) newStream() {
	s.detMu.Lock()
	defer s.detMu.Unlock()
	s.sniff, s.notTS = nil, false
}

// sniffPlayed notes that a live channel plays once its stream is seen to be
// MPEG-TS. What a source sends in place of a stream, such as an error page
// with a status of 200, is not a channel that played, and does not show
// again a channel that was hidden as failing (D138). It needs s.detMu.
func (h *Hub) sniffPlayed(s *session, b []byte) {
	if s.played.Load() || s.notTS {
		return
	}
	if room := mpegts.StartBytes - len(s.sniff); room > 0 {
		s.sniff = append(s.sniff, b[:min(len(b), room)]...)
	}
	_, ts, known := mpegts.Start(s.sniff)
	if !known {
		return
	}
	s.sniff = nil
	id, at, name, src := s.channelID, h.now(), s.channel, h.source(s.sourceID).Name
	if !ts {
		s.notTS = true
		h.log.Info("a channel's stream does not start as MPEG-TS, so the channel is not noted as played",
			"channel", name, "source", src)
		return
	}
	s.played.Store(true)
	h.note("that a channel played", func(ctx context.Context) error {
		was, err := h.store.NoteStreamPlayed(ctx, id, at)
		if was {
			h.log.Info("a channel hidden until it played again plays: it shows again", "channel", name, "source", src)
		}
		return err
	})
}

// streamID is how the admin knows a stream: its session's nonce.
func streamID(s *session) string { return strconv.FormatUint(s.nonce, 16) }

// StopStream ends the stream with the given ID, as Stream.ID gives it, for
// the reason given, which the log says; for a screen of a shared tuner, the
// screen alone (D93). It reports whether there was such a stream. A
// recording's stream is not stopped, since the recorder would play it
// again: a recording is called off instead (D89).
func (h *Hub) StopStream(id, reason string) bool {
	nonce, err := strconv.ParseUint(id, 16, 64)
	if err != nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[nonce]
	if !ok || s.ended || s.shared || s.deviceID < 0 {
		return false
	}
	h.endScreen(s, reason)
	return true
}
