// SPDX-License-Identifier: AGPL-3.0-or-later

package tsjoin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"overscan.gureet.ca/internal/mpegts"
	"overscan.gureet.ca/internal/tsinfo/tstest"
)

// timed is a PES packet's PID and timestamp, as the joined stream has them.
type timed struct {
	pid uint16
	ts  int64
}

// scan returns the PES packets of a stream, in order, and the number of
// packets whose continuity counter does not follow the one before on
// their PID.
func scan(t *testing.T, b []byte) ([]timed, int) {
	t.Helper()
	if len(b)%packetSize != 0 {
		t.Fatalf("stream of %d bytes is not whole packets", len(b))
	}
	var out []timed
	cc := map[uint16]byte{}
	seen := map[uint16]bool{}
	breaks := 0
	for i := 0; i < len(b); i += packetSize {
		p := mpegts.Packet(b[i : i+packetSize])
		pid := p.PID()
		if seen[pid] {
			want := cc[pid]
			if p.HasPayload() {
				want = (want + 1) & 0x0F
			}
			if p.CC() != want {
				breaks++
			}
		}
		cc[pid], seen[pid] = p.CC(), true
		if ts, ok := pesTime(p); ok {
			out = append(out, timed{pid, ts})
		}
	}
	return out, breaks
}

// noWait is a joiner whose clock is far ahead of everything, so that it
// never waits.
func noWait(w *bytes.Buffer) *Joiner {
	start := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	return New(context.Background(), w, Options{Start: start, Now: func() time.Time { return start.Add(1000 * time.Hour) }})
}

func TestJoinPlacesPiecesOnOneTimeline(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	for i, salt := range []string{"one", "two", "three"} {
		m := tstest.New()
		m.Program(0, 49, salt) // 2 s, every piece from 0
		j.Piece(time.Duration(2*i) * time.Second)
		if _, err := j.Write(m.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := j.End(); err != nil {
			t.Fatal(err)
		}
	}
	got, breaks := scan(t, out.Bytes())
	if breaks != 0 {
		t.Errorf("%d continuity counters do not run on", breaks)
	}
	var video, audio []int64
	for _, x := range got {
		switch x.pid {
		case tstest.VideoPID:
			video = append(video, x.ts)
		case tstest.AudioPID:
			audio = append(audio, x.ts)
		}
	}
	if len(video) != 150 || len(audio) != 150 {
		t.Fatalf("got %d pictures and %d sound frames, want 150 of each", len(video), len(audio))
	}
	for i := range video {
		if want := int64(i) * tstest.Frame; video[i] != want || audio[i] != want {
			t.Fatalf("frame %d at %d and %d, want %d", i, video[i], audio[i], want)
		}
	}
	if r := j.Reached(); r != 6*time.Second {
		t.Errorf("Reached() = %v, want 6s", r)
	}
}

func TestJoinNeverGoesBack(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.New()
	m.Program(0, 49, "one")
	j.Piece(0)
	j.Write(m.Bytes())
	// The next piece is given a place before the first one's end, as when
	// a programme ran on: it goes just after it.
	m = tstest.New()
	m.Program(0, 9, "two")
	j.Piece(time.Second)
	j.Write(m.Bytes())
	j.End()
	got, _ := scan(t, out.Bytes())
	var last int64 = -1
	for _, x := range got {
		if x.pid == tstest.VideoPID {
			if x.ts <= last {
				t.Fatalf("picture at %d after one at %d", x.ts, last)
			}
			last = x.ts
		}
	}
	if want := int64(59) * tstest.Frame; last != want {
		t.Errorf("last picture at %d, want %d", last, want)
	}
}

// A piece whose time falls between two pictures goes on the grid of the
// pictures before it, at the nearest place: the pictures keep their
// cadence through the join.
func TestJoinKeepsThePicturesCadence(t *testing.T) {
	for _, c := range []struct {
		at   time.Duration
		want int64 // the piece's first picture, in pictures
	}{
		{2013 * time.Millisecond, 50}, // 0.3 of a picture late: the next place
		{2033 * time.Millisecond, 51}, // 0.8 late: the one after
		{1990 * time.Millisecond, 50}, // early, which never goes back
		{3001 * time.Millisecond, 75}, // a gap of a second, and a little
		{10 * time.Second, 250},       // a long gap
	} {
		var out bytes.Buffer
		j := noWait(&out)
		m := tstest.New()
		m.Program(0, 49, "one") // 2 s
		j.Piece(0)
		j.Write(m.Bytes())
		j.End()
		m = tstest.New()
		m.Program(0, 9, "two")
		j.Piece(c.at)
		j.Write(m.Bytes())
		j.End()
		got, _ := scan(t, out.Bytes())
		var video []int64
		for _, x := range got {
			if x.pid == tstest.VideoPID {
				video = append(video, x.ts)
			}
		}
		if len(video) != 60 {
			t.Fatalf("at %v: %d pictures, want 60", c.at, len(video))
		}
		if video[50] != c.want*tstest.Frame {
			t.Errorf("at %v: the second piece's first picture at %d, want %d", c.at, video[50], c.want*tstest.Frame)
		}
		for i := 51; i < 60; i++ {
			if video[i]-video[i-1] != tstest.Frame {
				t.Fatalf("at %v: pictures %d and %d are %d apart", c.at, i-1, i, video[i]-video[i-1])
			}
		}
	}
}

func TestJoinLeavesOutSoundAlreadyCovered(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.New()
	m.Program(0, 49, "one")
	j.Piece(0)
	j.Write(m.Bytes())
	// The second piece's sound starts two frames before its first picture,
	// as an encoder's sound often does: those two frames overlap the
	// first piece's last sound.
	m = tstest.New()
	for i := 0; i < 10; i++ {
		m.AudioFrame(int64(i)*tstest.Frame, tstest.AudioContent(i, "two"))
		if i >= 2 {
			m.Picture(int64(i)*tstest.Frame, tstest.Content(i, "two"))
		}
	}
	j.Piece(2 * time.Second)
	j.Write(m.Bytes())
	j.End()
	got, breaks := scan(t, out.Bytes())
	if breaks != 0 {
		t.Errorf("%d continuity counters do not run on", breaks)
	}
	var audio []int64
	for _, x := range got {
		if x.pid == tstest.AudioPID {
			audio = append(audio, x.ts)
		}
	}
	for i := 1; i < len(audio); i++ {
		if audio[i] <= audio[i-1] {
			t.Fatalf("sound at %d after %d", audio[i], audio[i-1])
		}
	}
	// 50 frames of the first piece, and 8 of the second's 10.
	if len(audio) != 58 {
		t.Errorf("got %d sound frames, want 58", len(audio))
	}
	if want := int64(50) * tstest.Frame; audio[50] != want {
		t.Errorf("the second piece's sound starts at %d, want %d", audio[50], want)
	}
}

// Sound whose packets each hold several frames, as ffmpeg packs silence,
// covers the time up to the end of its last packet: the next piece's sound
// that starts before then is left out, so that no frame overlaps another.
func TestJoinLeavesOutSoundUnderAPackedPacket(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.New()
	// Pictures 0 to 49, and a packet of sound every fourth frame, which
	// lasts four: the last, at 48, lasts to 52.
	for i := 0; i < 50; i++ {
		m.Picture(int64(i)*tstest.Frame, tstest.Content(i, "one"))
		if i%4 == 0 {
			m.AudioFrame(int64(i)*tstest.Frame, tstest.AudioContent(i, "one"))
		}
	}
	j.Piece(0)
	j.Write(m.Bytes())
	m = tstest.New()
	m.Program(0, 9, "two")
	j.Piece(2 * time.Second)
	j.Write(m.Bytes())
	j.End()
	got, _ := scan(t, out.Bytes())
	var audio []int64
	for _, x := range got {
		if x.pid == tstest.AudioPID {
			audio = append(audio, x.ts)
		}
	}
	// 13 packets of the first piece, then the second's from 52.
	if len(audio) != 13+8 || audio[13] != 52*tstest.Frame {
		t.Errorf("sound at %v, want the second piece's from %d", audio, 52*tstest.Frame)
	}
}

func TestJoinWritesInPieces(t *testing.T) {
	m := tstest.New()
	m.Program(0, 24, "one")
	var whole, bits bytes.Buffer
	a := noWait(&whole)
	a.Piece(time.Minute)
	a.Write(m.Bytes())
	a.End()
	b := noWait(&bits)
	b.Piece(time.Minute)
	for data := m.Bytes(); len(data) > 0; {
		n := min(len(data), 100)
		b.Write(data[:n])
		data = data[n:]
	}
	b.End()
	if !bytes.Equal(whole.Bytes(), bits.Bytes()) {
		t.Error("the stream differs when it comes a little at a time")
	}
}

func TestJoinPieceWithoutPicture(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.New()
	j.Piece(0)
	j.Write(m.Bytes())
	if err := j.End(); !errors.Is(err, ErrNoPicture) {
		t.Errorf("End() = %v, want ErrNoPicture", err)
	}
	if out.Len() != 0 {
		t.Errorf("sent %d bytes of a piece without a picture", out.Len())
	}
}

// waitLog is a joiner that records how long it waits, and moves its clock
// by that.
func waitLog(out io.Writer, start time.Time) (j *Joiner, longest, total *time.Duration) {
	now := start
	longest, total = new(time.Duration), new(time.Duration)
	j = New(context.Background(), out, Options{Start: start, Lead: time.Second,
		Now: func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			*longest = max(*longest, d)
			*total += d
			now = now.Add(d)
			return nil
		}})
	return j, longest, total
}

// One picture whose timestamp puts it hours ahead, as a file with a wrong
// one can have, is waited for no longer than maxWait, whatever the length of
// its piece; the pictures after it, which go back to their own times, are
// not held up.
func TestJoinCutsTheWaitForAWildTimestamp(t *testing.T) {
	var out bytes.Buffer
	j, longest, total := waitLog(&out, time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC))
	m := tstest.New()
	m.Pictures(0, 9, "one")
	m.Picture(10*3600*clockRate, tstest.Content(10, "one"))
	m.Pictures(11, 12, "one")
	j.Piece(0)
	j.Write(m.Bytes())
	if err := j.End(); err != nil {
		t.Fatalf("End() = %v", err)
	}
	if *longest > maxWait || *total > maxWait+time.Second {
		t.Errorf("waited %v at once, %v in all; the most is %v", *longest, *total, maxWait)
	}
}

// A timestamp that jumps and goes on from there, as a file's can, is waited
// for once: the pictures after it keep their cadence from it, and none of
// them waits for the hours that the jump says.
func TestJoinWaitsOnceForAJumpThatGoesOn(t *testing.T) {
	var out bytes.Buffer
	j, longest, total := waitLog(&out, time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC))
	m := tstest.New()
	m.Pictures(0, 9, "one")
	for i := range 100 { // 4 s of pictures, 10 hours on
		m.Picture(10*3600*clockRate+int64(i)*tstest.Frame, tstest.Content(10+i, "one"))
	}
	j.Piece(0)
	j.Write(m.Bytes())
	if err := j.End(); err != nil {
		t.Fatalf("End() = %v", err)
	}
	// The wait for the jump, and the pictures after it at the pace they play.
	if *longest > maxWait || *total > maxWait+4*time.Second {
		t.Errorf("waited %v at once, %v in all; the most is %v and 4 s of pictures", *longest, *total, maxWait)
	}
	// And the next piece, placed after the last picture, waits for nothing.
	before := *total
	m = tstest.New()
	m.Pictures(0, 9, "two")
	j.Piece(0)
	j.Write(m.Bytes())
	j.End()
	if *total-before > time.Second {
		t.Errorf("the piece after waited %v", *total-before)
	}
}

// A video PID that is the PMT's own is not one: its packets are tables, and
// nothing is sent of a piece that names it.
func TestJoinRefusesAVideoPIDOfATable(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.Bare()
	pat := []byte{0x00, 0xB0, 13, 0x00, 0x01, 0xC1, 0, 0, 0x00, 0x01, 0xE0 | tstest.PMTPID>>8, tstest.PMTPID & 0xFF, 0, 0, 0, 0}
	m.Packet(0, true, append([]byte{0}, pat...), 0)
	streams := []byte{0x1B, 0xE0 | tstest.PMTPID>>8, tstest.PMTPID & 0xFF, 0xF0, 0}
	pmt := append([]byte{0x02, 0xB0, byte(9 + len(streams) + 4), 0x00, 0x01, 0xC1, 0, 0, 0xE0 | tstest.PMTPID>>8, tstest.PMTPID & 0xFF, 0xF0, 0}, streams...)
	m.Packet(tstest.PMTPID, true, append([]byte{0}, append(pmt, 0, 0, 0, 0)...), 0)
	for i := range 5 {
		pts := int64(i) * tstest.Frame
		pes := append([]byte{0, 0, 1, 0xE0, 0, 0, 0x80, 0x80, 5, 0x21 | byte(pts>>29)&0x0E, byte(pts >> 22), 0x01 | byte(pts>>14)&0xFE, byte(pts >> 7), 0x01 | byte(pts<<1)&0xFE}, tstest.Content(i, "one")[:100]...)
		m.Packet(tstest.PMTPID, true, pes, 0)
	}
	j.Piece(0)
	if _, err := j.Write(m.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := j.End(); !errors.Is(err, ErrNoPicture) || out.Len() != 0 {
		t.Errorf("End() = %v after %d bytes, want ErrNoPicture and none", err, out.Len())
	}
}

func TestJoinSendsNothingOfAPieceWithoutAPicture(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.New()
	// Sound for longer than the joiner holds a piece for, and no picture.
	for i := range 2 * maxHold {
		m.AudioFrame(int64(i)*clockRate/50, tstest.AudioContent(i, "one"))
	}
	j.Piece(0)
	if _, err := j.Write(m.Bytes()); err != nil {
		t.Fatalf("Write() = %v", err)
	}
	if err := j.End(); !errors.Is(err, ErrNoPicture) {
		t.Errorf("End() = %v, want ErrNoPicture", err)
	}
	if out.Len() != 0 {
		t.Errorf("sent %d bytes of a piece with sound alone", out.Len())
	}
}

func TestJoinMovesClockReferences(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	for i := 0; i < 2; i++ {
		m := tstest.New()
		m.Packet(tstest.VideoPID, false, nil, 0) // stands in for one with a PCR, below
		m.Program(0, 24, "x")
		b := m.Bytes()
		// The stuffing packet becomes one whose adaptation field holds a
		// clock reference of 63000 (0.7 s) with an extension of 5.
		pkt := b[2*packetSize : 3*packetSize]
		pkt[3] = pkt[3]&0x0F | 0x20 // adaptation only
		pkt[4], pkt[5] = 183, 0x10
		pcr := int64(63000)
		pkt[6], pkt[7], pkt[8], pkt[9] = byte(pcr>>25), byte(pcr>>17), byte(pcr>>9), byte(pcr>>1)
		pkt[10], pkt[11] = byte(pcr<<7)&0x80|0x7E, 5
		j.Piece(time.Duration(i) * time.Second)
		j.Write(b)
		j.End()
	}
	b := out.Bytes()
	var pcrs []int64
	for i := 0; i < len(b); i += packetSize {
		p := mpegts.Packet(b[i : i+packetSize])
		if v, ok := readPCR(p); ok {
			pcrs = append(pcrs, v)
			if p[11] != 5 || p[10]&0x7E != 0x7E {
				t.Error("the clock reference's extension or reserved bits changed")
			}
		}
	}
	if len(pcrs) != 2 || pcrs[0] != 63000 || pcrs[1] != 63000+clockRate {
		t.Errorf("clock references %v, want [63000 %d]", pcrs, 63000+clockRate)
	}
}

func TestJoinWrapsTimestamps(t *testing.T) {
	var out bytes.Buffer
	j := noWait(&out)
	m := tstest.New()
	m.Program(0, 1, "one")
	j.Piece(0)
	j.Write(m.Bytes())
	m = tstest.New()
	m.Program(0, 1, "two")
	at := 30 * time.Hour // past where 33 bits wrap, about 26.5 hours
	j.Piece(at)
	j.Write(m.Bytes())
	j.End()
	got, _ := scan(t, out.Bytes())
	want := (int64(at.Seconds()*clockRate) + tstest.Frame) & mask
	if last := got[len(got)-1]; last.ts != want {
		t.Errorf("timestamp after 30 hours %d, want %d", last.ts, want)
	}
	if r := j.Reached(); r != at+80*time.Millisecond {
		t.Errorf("Reached() = %v, want %v", r, at+80*time.Millisecond)
	}
}

// clockWriter notes, for each write, the time on a fake clock and the
// latest picture in it.
type clockWriter struct {
	now    *time.Time
	start  time.Time
	ahead  time.Duration // the most that a picture was ahead of the clock
	frames int
}

func (c *clockWriter) Write(b []byte) (int, error) {
	for i := 0; i+packetSize <= len(b); i += packetSize {
		p := mpegts.Packet(b[i : i+packetSize])
		if ts, ok := pesTime(p); ok && p.PID() == tstest.VideoPID {
			c.frames++
			if d := c.start.Add(time.Duration(ts) * time.Second / clockRate).Sub(*c.now); d > c.ahead {
				c.ahead = d
			}
		}
	}
	return len(b), nil
}

func TestJoinKeepsToTheClock(t *testing.T) {
	start := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	now := start
	w := &clockWriter{now: &now, start: start}
	var slept time.Duration
	j := New(context.Background(), w, Options{Start: start, Lead: time.Second,
		Now: func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			slept += d
			now = now.Add(d)
			return nil
		}})
	m := tstest.New()
	m.Program(0, 99, "one") // 4 s
	j.Piece(0)
	j.Write(m.Bytes())
	j.End()
	if w.frames != 100 {
		t.Fatalf("sent %d pictures, want 100", w.frames)
	}
	if w.ahead > time.Second {
		t.Errorf("a picture went %v ahead of the clock, more than the lead", w.ahead)
	}
	// The last picture, at 3.96 s, waits until 2.96 s.
	if want := 2960 * time.Millisecond; slept != want {
		t.Errorf("slept %v, want %v", slept, want)
	}
}

func TestJoinStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	start := time.Now()
	var out bytes.Buffer
	j := New(ctx, &out, Options{Start: start, Lead: 0})
	m := tstest.New()
	m.Program(0, 249, "one") // 10 s
	j.Piece(0)
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	if _, err := j.Write(m.Bytes()); !errors.Is(err, context.Canceled) {
		t.Errorf("Write() = %v, want context.Canceled", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the joiner went on waiting after its context ended")
	}
}
