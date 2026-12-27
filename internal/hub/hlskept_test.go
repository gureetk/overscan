// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"fmt"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hlscut"
)

// A media playlist lists only segments that the feed's buffer still keeps,
// as a request for a segment answers 404 for one that it let go (RFC 8216:
// a segment that a playlist lists stays until it has left the playlist), and
// counts its media sequence from the first one that it lists.
func TestPlaylistListsOnlySegmentsThatAreKept(t *testing.T) {
	shortChunks(t, 1000)
	b, clock := newTestShift(t, 30*time.Second)
	f := newFeed("", nil, b, playerPace)

	// Three files of the stream, 40 seconds apart: the first is let go as
	// the third starts.
	chunk := make([]byte, 1000)
	for i := 0; i < 3; i++ {
		if i > 0 {
			clock.add(40 * time.Second)
		}
		if _, err := b.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	start := b.firstKept()
	if start != 1000 {
		t.Fatalf("the buffer keeps from %d, want 1000", start)
	}
	// Six segments of 500 bytes: the first two are in the file that went.
	for i := 0; i < 6; i++ {
		f.add(hlscut.Segment{Off: int64(i) * 500, Len: 500, Duration: 4 * time.Second, Key: true})
	}

	p := readMedia(t, f.mediaPlaylist())
	if p.seq != 2 || len(p.names) != 4 {
		t.Errorf("the playlist starts at %d and lists %d segments %v, want 4 from 2", p.seq, len(p.names), p.names)
	}
	for i, name := range p.names {
		seq := int64(p.seq + i)
		if want := fmt.Sprintf("%d.ts", seq); name != want {
			t.Errorf("segment %d is named %q, want %q", i, name, want)
		}
		seg, ok := f.segment(seq)
		if !ok || !b.keeps(seg.Off, seg.Len) {
			t.Errorf("the playlist lists segment %d, which the buffer lets go", seq)
		}
	}
}

// A buffer that keeps none of the segments, because it is closed or has let
// go of all that it had, lists none, and the playlist says which sequence
// comes next.
func TestPlaylistOfABufferThatKeepsNone(t *testing.T) {
	shortChunks(t, 1000)
	b, _ := newTestShift(t, 30*time.Second)
	f := newFeed("", nil, b, playerPace)
	if _, err := b.Write(make([]byte, 1000)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		f.add(hlscut.Segment{Off: int64(i) * 100, Len: 100, Duration: 4 * time.Second, Key: true})
	}
	if p := readMedia(t, f.mediaPlaylist()); len(p.names) != 6 || p.seq != 0 {
		t.Fatalf("with the buffer open: %d segments from %d, want 6 from 0", len(p.names), p.seq)
	}
	b.close()
	p := readMedia(t, f.mediaPlaylist())
	if len(p.names) != 0 || p.seq != 6 {
		t.Errorf("with the buffer closed: %v from %d, want none and 6 next", p.names, p.seq)
	}
}
