// SPDX-License-Identifier: AGPL-3.0-or-later

package tsjoin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"overscan.gureet.ca/internal/mpegts"
	"overscan.gureet.ca/internal/tsinfo/tstest"
)

// FuzzJoin joins whatever it is given, cut into pieces and written in
// parts: the joiner must not fail, must not wait longer at once than
// maxWait, and must send nothing of a piece that ends with no picture; and
// what it sends must be whole packets, each with its sync byte, whose
// continuity counters run on.
func FuzzJoin(f *testing.F) {
	// Small pieces, so that the fuzzer's mutations reach every part: a few
	// pictures of a few bytes, each with a frame of sound.
	small := func(salt string) []byte {
		m := tstest.New()
		for i := range 6 {
			pts := int64(i) * clockRate / 25
			m.Picture(pts, []byte(fmt.Sprintf("%s picture %d", salt, i)))
			m.AudioFrame(pts, []byte(fmt.Sprintf("%s sound %d", salt, i)))
		}
		return m.Bytes()
	}
	f.Add(small("one"), uint8(0), uint16(188))
	f.Add(append(small("one"), small("two")...), uint8(1), uint16(1000))
	f.Add(append(small("one"), small("two")...), uint8(2), uint16(7))
	f.Add([]byte{mpegts.SyncByte, 0x40, 0x00, 0x10}, uint8(3), uint16(1))
	f.Fuzz(func(t *testing.T, data []byte, pieces uint8, part uint16) {
		n := int(pieces%4) + 1
		size := int(part%4096) + 1
		var out bytes.Buffer
		start := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
		var longest time.Duration
		j := New(context.Background(), &out, Options{Start: start, Lead: 3 * time.Second,
			Now: func() time.Time { return start },
			Sleep: func(_ context.Context, d time.Duration) error {
				longest = max(longest, d)
				return nil
			}})
		each := len(data)/n + 1
		for k := 0; k < n && k*each < len(data); k++ {
			piece := data[k*each : min(len(data), (k+1)*each)]
			j.Piece(time.Duration(k) * time.Second)
			before := out.Len()
			for len(piece) > 0 {
				w := min(size, len(piece))
				if _, err := j.Write(piece[:w]); err != nil {
					t.Fatalf("write: %v", err)
				}
				piece = piece[w:]
			}
			if err := j.End(); errors.Is(err, ErrNoPicture) && out.Len() != before {
				t.Fatalf("a piece with no picture sent %d bytes", out.Len()-before)
			}
		}
		if longest > maxWait {
			t.Fatalf("waited %v at once, more than %v", longest, maxWait)
		}
		b := out.Bytes()
		if len(b)%packetSize != 0 {
			t.Fatalf("%d bytes sent, not whole packets", len(b))
		}
		cc := map[uint16]byte{}
		seen := map[uint16]bool{}
		for i := 0; i < len(b); i += packetSize {
			p := mpegts.Packet(b[i : i+packetSize])
			if p[0] != mpegts.SyncByte {
				t.Fatalf("packet %d has no sync byte", i/packetSize)
			}
			pid := p.PID()
			if seen[pid] {
				want := cc[pid]
				if p.HasPayload() {
					want = (want + 1) & 0x0F
				}
				if p.CC() != want {
					t.Fatalf("packet %d on PID %d has counter %d, want %d", i/packetSize, pid, p.CC(), want)
				}
			}
			cc[pid], seen[pid] = p.CC(), true
		}
	})
}
