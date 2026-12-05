// SPDX-License-Identifier: AGPL-3.0-or-later

package hls

import (
	"fmt"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/memtest"
)

// manySegments is a playlist of 2 MiB, the most that the hub reads, that
// lists as many segments as it can, numbered from 7.
func manySegments(ended bool) []byte {
	head := "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:7\n"
	end := ""
	if ended {
		end = "#EXT-X-ENDLIST\n"
	}
	return []byte(head + strings.Repeat("a\n", (2<<20-len(head)-len(end)-8)/2) + "last.ts\n" + end)
}

// TestPlaylistOfAMillionSegments checks that of a playlist that lists more
// segments than MaxSegments only the last are kept, and that reading it
// takes little more memory than the playlist.
func TestPlaylistOfAMillionSegments(t *testing.T) {
	data := manySegments(false)
	var pl *MediaPlaylist
	allocated := memtest.Allocated(func() { pl = ParseMedia(data, playlistBase) })
	if allocated > 8 {
		t.Errorf("a playlist of %d KiB took %.0f MiB to read", len(data)>>10, allocated)
	}
	listed := strings.Count(string(data), "\n") - 3
	if pl.Listed != listed || len(pl.Segments) != MaxSegments || pl.Ended || pl.Unsupported != "" {
		t.Fatalf("%d segments of %d listed, want %d of %d; ended %v, unsupported %q",
			len(pl.Segments), pl.Listed, MaxSegments, listed, pl.Ended, pl.Unsupported)
	}
	first, last := pl.Segments[0], pl.Segments[MaxSegments-1]
	if want := int64(7 + listed - MaxSegments); first.Seq != want || first.URI() != "http://streams.example/live/a" {
		t.Errorf("first kept: %d %q, want %d", first.Seq, first.URI(), want)
	}
	if want := int64(7 + listed - 1); last.Seq != want || last.Line != "last.ts" || last.URI() != "http://streams.example/live/last.ts" {
		t.Errorf("last: %d %q %q, want %d", last.Seq, last.Line, last.URI(), want)
	}
	if cap(pl.Segments) != MaxSegments {
		t.Errorf("keeps room for %d segments", cap(pl.Segments))
	}

	// One that has ended is played from its start, so it cannot be.
	if pl := ParseMedia(manySegments(true), playlistBase); !pl.Ended || pl.Unsupported != fmt.Sprintf("more than %d segments", MaxSegments) {
		t.Errorf("ended: %v, unsupported %q", pl.Ended, pl.Unsupported)
	}
	// Nor can a list of streams as long.
	if pl := ParseMedia([]byte("#EXTM3U\n"+strings.Repeat("a.ts\n", MaxSegments+1)), playlistBase); pl.Unsupported == "" {
		t.Errorf("a list of %d streams is played", pl.Listed)
	}
}

// TestPlaylistOfMaxSegments checks that a playlist that has ended with
// MaxSegments segments is played whole.
func TestPlaylistOfMaxSegments(t *testing.T) {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:1\n")
	for n := range MaxSegments {
		fmt.Fprintf(&b, "#EXTINF:1,\n%d.ts\n", n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	pl := ParseMedia([]byte(b.String()), playlistBase)
	if len(pl.Segments) != MaxSegments || pl.Listed != MaxSegments || pl.Unsupported != "" {
		t.Fatalf("%d segments of %d, unsupported %q", len(pl.Segments), pl.Listed, pl.Unsupported)
	}
	for i, seg := range pl.Segments {
		if seg.Seq != int64(i) || seg.Line != fmt.Sprintf("%d.ts", i) {
			t.Fatalf("segment %d: %d %q", i, seg.Seq, seg.Line)
		}
	}
}
