// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"overscan.gureet.ca/internal/mpegts"
	"overscan.gureet.ca/internal/tsinfo/tstest"
	"overscan.gureet.ca/internal/tsjoin"
)

// A channel's programmes, each of which ffmpeg makes as a whole number of
// pictures and so runs over its time by part of one, stay on the clock
// through many joins: each piece starts from where the stream reached, so
// that what each runs over does not add up.
func TestOwnPiecesKeepToTheClock(t *testing.T) {
	const (
		rate      = 25
		programme = 2010 * time.Millisecond // 50.25 pictures
		joins     = 40
	)
	start := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	j := tsjoin.New(context.Background(), &out, tsjoin.Options{Start: start,
		Now: func() time.Time { return start.Add(1000 * time.Hour) }})
	var firsts []int // the index of each piece's first picture in the stream
	total := 0
	for k := range joins {
		at := start.Add(time.Duration(k) * programme)
		stop := at.Add(programme)
		from := pieceFrom(at, start, j.Reached())
		// ffmpeg makes the pictures that cover the time from from to the
		// programme's end, the last of them running over it.
		n := int(math.Ceil(stop.Sub(from).Seconds() * rate))
		m := tstest.New()
		m.Pictures(0, n-1, "piece")
		j.Piece(from.Sub(start))
		if _, err := j.Write(m.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := j.End(); err != nil {
			t.Fatal(err)
		}
		firsts = append(firsts, total)
		total += n
	}

	// The pictures run on, one after another, through every join.
	b := out.Bytes()
	var pts []int64
	for i := 0; i+mpegts.PacketSize <= len(b); i += mpegts.PacketSize {
		p := mpegts.Packet(b[i : i+mpegts.PacketSize])
		if p.PID() != tstest.VideoPID || !p.Start() {
			continue
		}
		if v, _, _, ok := mpegts.Timestamps(p.Payload()); ok {
			pts = append(pts, v)
		}
	}
	if len(pts) != total {
		t.Fatalf("%d pictures in the stream, want %d", len(pts), total)
	}
	for i := 1; i < len(pts); i++ {
		if pts[i]-pts[i-1] != int64(mpegts.ClockRate/rate) {
			t.Fatalf("picture %d follows the one before by %d", i, pts[i]-pts[i-1])
		}
	}
	// Each programme starts on the stream's clock less than a picture after
	// its time.
	step := int64(mpegts.ClockRate / rate)
	for k, i := range firsts {
		due := int64(k) * programme.Milliseconds() * mpegts.ClockRate / 1000
		if off := pts[i] - pts[0] - due; off < 0 || off >= step {
			t.Errorf("programme %d starts %d ticks of 90 kHz after its time on the stream's clock, want 0 to %d", k, off, step-1)
		}
	}
}
