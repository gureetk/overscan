// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tsjoin joins the MPEG-TS streams that ffmpeg makes of a channel's
// programmes, one after another, into one stream whose clock and counters
// run on, and sends it at the pace at which it plays (D158, D161).
//
// Each programme is a piece: a run of ffmpeg from a file, or of the card,
// in the channel's one form, which starts its timestamps and counters where
// ffmpeg starts every output. The joiner moves each piece's timestamps, its
// program clock references and its PES packets' presentation and decoding
// timestamps alike, so that its first picture is decoded at the place on
// the stream's timeline that the piece is given, and never before or with
// the last picture of the piece before it. It makes each PID's continuity
// counter run on from the piece before, and leaves out, at a piece's start,
// the sound that the piece before has covered already. It sends a picture
// only once the clock has nearly reached it, so that the stream goes out at
// the pace at which it plays, a little ahead.
//
// Written from the standard for MPEG-TS, ITU-T H.222.0: the transport
// packet and its continuity counter, the adaptation field and its program
// clock reference, the PES packet's header and its timestamps.
package tsjoin

import (
	"context"
	"errors"
	"io"
	"time"

	"overscan.gureet.ca/internal/mpegts"
)

const (
	packetSize = mpegts.PacketSize
	clockRate  = mpegts.ClockRate

	// wrap is where 33-bit timestamps wrap around, and mask keeps a
	// timestamp to them.
	wrap = int64(1) << 33
	mask = wrap - 1

	// maxHold is how many packets of a piece are held while the joiner
	// looks for its first picture, which places the piece: ffmpeg's first
	// comes within a few packets. What is held past that is let go, and a
	// picture that comes later places the piece without it; a piece that
	// ends with no picture sends nothing.
	maxHold = 8192

	// maxWait is the longest that the joiner waits for the clock at once.
	// A picture that its timestamp puts further ahead than that, as a
	// file's wrong timestamp can put one hours on, is not waited for: see
	// pace.
	maxWait = 10 * time.Second

	// maxStep is the longest gap between two PES packets of a PID that
	// counts as their step, for the sound left out at a piece's start.
	maxStep = clockRate / 2

	// sendBytes is how much the joiner gathers before it sends it on.
	sendBytes = 64 << 10
)

// ErrNoPicture is why a piece placed nothing: it ended before it held a
// picture.
var ErrNoPicture = errors.New("the piece held no picture")

// Joiner joins pieces into one stream that it writes to its writer. Its
// methods are for one goroutine.
type Joiner struct {
	ctx   context.Context
	w     io.Writer
	flush func()
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	lead  time.Duration
	start time.Time // when the timeline's place 0 plays

	out []byte // packets to send

	cc     map[uint16]byte // the last continuity counter sent, by PID
	seenCC map[uint16]bool
	last   map[uint16]*track // the last PES packet sent, by PID

	// base is the timeline's place of the stream's content time 0: the
	// first piece's first decoding time, in 90 kHz; paced is the first
	// picture's timeline place, which plays at start.
	base, paced     int64
	based, didPaced bool

	p piece
}

// track is what the joiner sent last of a PID: its last PES packet's
// decoding time, or presentation time where it has none, on the timeline
// in 90 kHz, and the step from the one before it, 0 if not known.
type track struct {
	ts, step int64
}

// piece is the piece that the joiner joins now.
type piece struct {
	at       int64 // where its content time 0 goes, in 90 kHz from the timeline's 0
	open     bool
	carry    []byte   // a packet cut short by a write
	held     [][]byte // packets held until the piece is placed
	placed   bool
	delta    int64 // added to its timestamps
	pmtPID   uint16
	video    uint16
	hasPMT   bool
	pictured bool // a picture of it was sent
	// settled marks the PIDs other than the video's whose first PES packet
	// of the piece was kept; dropping those whose PES packet is being left
	// out, continuation and all.
	settled  map[uint16]bool
	dropping map[uint16]bool
}

// Options are a Joiner's settings.
type Options struct {
	// Start is when the timeline's place 0 plays: a piece given place at
	// plays from Start+at.
	Start time.Time
	// Lead is how far ahead of the clock the joiner may send.
	Lead time.Duration
	// Flush, if not nil, is called after each send.
	Flush func()
	// Now and Sleep tell the time and wait; time.Now and a sleep that ends
	// with its context if nil.
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error
}

// New returns a joiner that writes to w until ctx ends.
func New(ctx context.Context, w io.Writer, o Options) *Joiner {
	j := &Joiner{ctx: ctx, w: w, flush: o.Flush, now: o.Now, sleep: o.Sleep, lead: o.Lead, start: o.Start,
		cc: map[uint16]byte{}, seenCC: map[uint16]bool{}, last: map[uint16]*track{}}
	if j.now == nil {
		j.now = time.Now
	}
	if j.sleep == nil {
		j.sleep = sleepContext
	}
	if j.flush == nil {
		j.flush = func() {}
	}
	return j
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Piece begins a piece whose content time 0, its first picture, goes at at
// on the timeline: from the start, or later where the piece before it ran
// on past at. A piece that is open is ended first.
func (j *Joiner) Piece(at time.Duration) {
	if j.p.open {
		_ = j.End()
	}
	j.p = piece{at: int64(at.Seconds() * clockRate), open: true,
		settled: map[uint16]bool{}, dropping: map[uint16]bool{}}
}

// End ends the piece: what is left of it is sent, and a packet cut short is
// left out. It returns ErrNoPicture if the piece placed no picture, or the
// writer's error.
func (j *Joiner) End() error {
	if !j.p.open {
		return nil
	}
	pictured := j.p.pictured
	j.p.open = false
	j.p.carry, j.p.held = nil, nil
	if err := j.send(); err != nil {
		return err
	}
	if !pictured {
		return ErrNoPicture
	}
	return nil
}

// Reached returns where the stream has reached on the timeline: just after
// its last picture, 0 before the first.
func (j *Joiner) Reached() time.Duration {
	v, ok := j.videoTrack()
	if !ok || !j.based {
		return 0
	}
	return time.Duration(float64(v.ts+v.step-j.base) / clockRate * float64(time.Second))
}

// videoTrack returns what was sent last of the video, the piece's or, when
// it has none yet, the last piece's.
func (j *Joiner) videoTrack() (track, bool) {
	if j.p.hasPMT {
		if t, ok := j.last[j.p.video]; ok {
			return *t, true
		}
	}
	var best track
	found := false
	for _, t := range j.last {
		if !found || t.ts > best.ts {
			best, found = *t, true
		}
	}
	return best, found
}

// Write takes the next bytes of the piece. It waits while the stream is
// ahead of the clock by more than the lead, and fails with the writer's
// error, or the context's.
func (j *Joiner) Write(b []byte) (int, error) {
	if !j.p.open {
		return 0, errors.New("tsjoin: no piece is open")
	}
	n := len(b)
	if len(j.p.carry) > 0 {
		need := packetSize - len(j.p.carry)
		if len(b) < need {
			j.p.carry = append(j.p.carry, b...)
			return n, nil
		}
		pkt := append(j.p.carry, b[:need]...)
		j.p.carry = nil
		b = b[need:]
		if err := j.packet(pkt); err != nil {
			return n, err
		}
	}
	for len(b) > 0 {
		if b[0] != mpegts.SyncByte {
			// Out of step: find the next packet.
			b = b[1:]
			continue
		}
		if len(b) < packetSize {
			j.p.carry = append([]byte(nil), b...)
			break
		}
		pkt := make([]byte, packetSize)
		copy(pkt, b[:packetSize])
		b = b[packetSize:]
		if err := j.packet(pkt); err != nil {
			return n, err
		}
	}
	return n, j.send()
}

// packet takes one packet of the piece.
func (j *Joiner) packet(pkt []byte) error {
	p := mpegts.Packet(pkt)
	pid := p.PID()
	if p.Start() {
		switch {
		case pid == 0:
			if pmts := mpegts.PAT(mpegts.Section(p.Payload())); len(pmts) > 0 {
				j.p.pmtPID = pmts[0]
			}
		case pid == j.p.pmtPID && j.p.pmtPID != 0 && !j.p.hasPMT:
			streams := mpegts.PMT(mpegts.Section(p.Payload()))
			// A video PID that is the PAT's or the PMT's own is not one:
			// those packets are tables, which carry no picture.
			if e, ok := mpegts.Clock(streams); ok && e.PID != 0 && e.PID != j.p.pmtPID {
				j.p.video, j.p.hasPMT = e.PID, true
			}
		}
	}
	if j.p.placed {
		return j.emit(pkt)
	}
	j.p.held = append(j.p.held, pkt)
	if t, ok := pesTime(p); ok && j.p.hasPMT && pid == j.p.video {
		j.place(t)
	} else if len(j.p.held) >= maxHold {
		// No picture has come yet. What was held is let go, so that the
		// piece does not fill the memory, and what comes is held and let go
		// the same way, until a picture places the piece. One that has none
		// when it ends, sound alone for instance, sends nothing, as one
		// that ends before its picture does not.
		j.p.held = nil
		return nil
	}
	if !j.p.placed {
		return nil
	}
	held := j.p.held
	j.p.held = nil
	for _, h := range held {
		if err := j.emit(h); err != nil {
			return err
		}
	}
	return nil
}

// place places the piece, given its first picture's decoding time, raw:
// at its place on the timeline, or just after the last picture sent where
// that is later.
func (j *Joiner) place(first int64) {
	if !j.based {
		j.base, j.based = first, true
	}
	delta := j.p.at + j.base - first
	if v, ok := j.last[j.p.video]; ok && j.p.hasPMT {
		pos := first + delta
		if step := v.step; step > 1 {
			// The piece's first picture goes on the grid of the pictures
			// before it, at the place nearest its time and after the last
			// of them, so that the pictures keep their cadence through
			// the join: a player that reckons the frame rate from the
			// timestamps finds one rate. A piece before that ran over its
			// time, as one of a whole number of pictures can by up to
			// one, puts this one later than its time; so that this does
			// not add up through the joins, the caller starts each piece
			// from where the stream has reached (Reached).
			k := (pos - v.ts + step/2) / step
			if k < 1 {
				k = 1
			}
			pos = v.ts + k*step
		} else if pos <= v.ts {
			pos = v.ts + 1
		}
		delta = pos - first
	}
	j.p.delta, j.p.placed = delta, true
}

// emit moves one packet of a placed piece onto the timeline, runs its
// counter on, and queues it to send, waiting for the clock where it starts
// a picture that is ahead of it.
func (j *Joiner) emit(pkt []byte) error {
	p := mpegts.Packet(pkt)
	pid := p.PID()
	if pcr, ok := readPCR(p); ok {
		writePCR(p, pcr+j.p.delta)
	}
	if t, ok := pesTime(p); ok && pid != 0 && pid != j.p.pmtPID {
		moved := t + j.p.delta
		if pid != j.p.video && !j.p.settled[pid] {
			// Sound that the piece before covered already is left out:
			// what starts before the end of its last packet, which lasts
			// as long as the one before it, as ffmpeg makes them. A packet
			// can hold many frames, as ffmpeg packs silence.
			if tr, ok := j.last[pid]; ok && moved < tr.ts+tr.step {
				j.p.dropping[pid] = true
				return nil
			}
			j.p.settled[pid] = true
		}
		j.p.dropping[pid] = false
		movePES(p, j.p.delta)
		tr := j.last[pid]
		if tr == nil {
			tr = &track{}
			j.last[pid] = tr
		} else if d := moved - tr.ts; d > 0 && d <= maxStep {
			tr.step = d
		}
		tr.ts = moved
		if pid == j.p.video {
			j.p.pictured = true
			if err := j.pace(moved); err != nil {
				return err
			}
		}
	} else if j.p.dropping[pid] {
		return nil
	}
	if j.seenCC[pid] {
		cc := j.cc[pid]
		if p.HasPayload() {
			cc = (cc + 1) & 0x0F
		}
		p.SetCC(cc)
	}
	j.cc[pid], j.seenCC[pid] = p.CC(), true
	j.out = append(j.out, pkt...)
	if len(j.out) >= sendBytes {
		return j.send()
	}
	return nil
}

// pace waits, before a picture at t on the timeline is sent, until the clock
// is within the lead of it. The first picture plays at the start.
//
// A picture that is due more than maxWait ahead has a timestamp that is
// wrong, or a place that is: waiting for it would stand the stream still for
// as long as it says, and so would each picture after it. It is waited for
// maxWait, and the timeline's start is moved back by the rest, so that the
// pictures after it keep their cadence from it and wait for nothing more.
func (j *Joiner) pace(t int64) error {
	if !j.didPaced {
		j.paced, j.didPaced = t, true
	}
	due := j.start.Add(time.Duration(float64(t-j.paced) / clockRate * float64(time.Second)))
	wait := due.Sub(j.now()) - j.lead
	if wait <= 0 {
		return nil
	}
	if wait > maxWait {
		j.start = j.start.Add(maxWait - wait)
		wait = maxWait
	}
	if err := j.send(); err != nil {
		return err
	}
	return j.sleep(j.ctx, wait)
}

// send writes what is queued.
func (j *Joiner) send() error {
	if err := j.ctx.Err(); err != nil {
		return err
	}
	if len(j.out) == 0 {
		return nil
	}
	_, err := j.w.Write(j.out)
	j.out = j.out[:0]
	if err == nil {
		j.flush()
	}
	return err
}

// adaptation returns the length of p's adaptation field with its length
// byte, 0 if it has none, or -1 if it is not valid.
func adaptation(p mpegts.Packet) int {
	if p[3]&0x20 == 0 {
		return 0
	}
	n := int(p[4])
	if n > packetSize-5 {
		return -1
	}
	return 1 + n
}

// readPCR returns the base of p's program clock reference, in 90 kHz.
func readPCR(p mpegts.Packet) (int64, bool) {
	if n := adaptation(p); n < 8 || p[5]&0x10 == 0 {
		return 0, false
	}
	b := p[6:12]
	return int64(b[0])<<25 | int64(b[1])<<17 | int64(b[2])<<9 | int64(b[3])<<1 | int64(b[4])>>7, true
}

// writePCR sets the base of p's program clock reference, keeping its
// extension.
func writePCR(p mpegts.Packet, v int64) {
	v &= mask
	b := p[6:12]
	b[0], b[1], b[2], b[3] = byte(v>>25), byte(v>>17), byte(v>>9), byte(v>>1)
	b[4] = byte(v<<7)&0x80 | b[4]&0x7F
}

// pes returns the PES header that p's payload starts with, if p starts a
// PES packet with a timestamp: its bytes from the start code on.
func pes(p mpegts.Packet) []byte {
	if !p.Start() {
		return nil
	}
	pl := p.Payload()
	if len(pl) < 14 || pl[0] != 0 || pl[1] != 0 || pl[2] != 1 || pl[7]&0x80 == 0 {
		return nil
	}
	if pl[7]&0x40 != 0 && len(pl) < 19 {
		return nil
	}
	return pl
}

// pesTime returns the decoding time of the PES packet that p starts, or its
// presentation time where it gives none, raw, in 90 kHz.
func pesTime(p mpegts.Packet) (int64, bool) {
	h := pes(p)
	if h == nil {
		return 0, false
	}
	if h[7]&0x40 != 0 {
		return readTS(h[14:19]), true
	}
	return readTS(h[9:14]), true
}

// movePES adds delta to the timestamps of the PES packet that p starts.
func movePES(p mpegts.Packet, delta int64) {
	h := pes(p)
	if h == nil {
		return
	}
	writeTS(h[9:14], readTS(h[9:14])+delta)
	if h[7]&0x40 != 0 {
		writeTS(h[14:19], readTS(h[14:19])+delta)
	}
}

// readTS reads a timestamp of a PES header's five bytes.
func readTS(b []byte) int64 {
	return int64(b[0]>>1&0x07)<<30 | int64(b[1])<<22 | int64(b[2]>>1)<<15 | int64(b[3])<<7 | int64(b[4]>>1)
}

// writeTS writes a timestamp into a PES header's five bytes, keeping their
// prefix and marker bits.
func writeTS(b []byte, v int64) {
	v &= mask
	b[0] = b[0]&0xF1 | byte(v>>29)&0x0E
	b[1] = byte(v >> 22)
	b[2] = byte(v>>14)&0xFE | b[2]&0x01
	b[3] = byte(v >> 7)
	b[4] = byte(v<<1)&0xFE | b[4]&0x01
}
