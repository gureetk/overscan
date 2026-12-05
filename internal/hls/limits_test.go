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
	if allocated > 12 {
		t.Errorf("a playlist of %d KiB took %.0f MiB to read", len(data)>>10, allocated)
	}
	listed := strings.Count(string(data), "\n") - 3
	if pl.Listed != listed || len(pl.Segments) != MaxSegments || pl.Ended || pl.Unsupported != "" || pl.Whole() {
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

	// One that has ended keeps its last segments as well, and says that
	// it is not whole; so does a list of streams as long.
	if pl := ParseMedia(manySegments(true), playlistBase); !pl.Ended || pl.Whole() || len(pl.Segments) != MaxSegments || pl.Unsupported != "" {
		t.Errorf("ended: %v, whole %v, %d segments, unsupported %q", pl.Ended, pl.Whole(), len(pl.Segments), pl.Unsupported)
	}
	if pl := ParseMedia([]byte("#EXTM3U\n"+strings.Repeat("a.ts\n", MaxSegments+1)), playlistBase); pl.Whole() {
		t.Errorf("a list of %d streams is whole", pl.Listed)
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
	if len(pl.Segments) != MaxSegments || pl.Listed != MaxSegments || pl.Unsupported != "" || !pl.Whole() {
		t.Fatalf("%d segments of %d, unsupported %q", len(pl.Segments), pl.Listed, pl.Unsupported)
	}
	for i, seg := range pl.Segments {
		if seg.Seq != int64(i) || seg.Line != fmt.Sprintf("%d.ts", i) {
			t.Fatalf("segment %d: %d %q", i, seg.Seq, seg.Line)
		}
	}
}

// TestOtherPlaylistsOfTwoMiB checks that the rest of a playlist of 2 MiB,
// the most that the hub reads, takes little memory to read: a key's tag
// before each segment, one tag of many attributes, and a master playlist
// of many variants and audio groups.
func TestOtherPlaylistsOfTwoMiB(t *testing.T) {
	const size = 2 << 20
	fill := func(head, unit string) []byte {
		return []byte(head + strings.Repeat(unit, (size-len(head))/len(unit)))
	}
	media := "#EXTM3U\n#EXT-X-TARGETDURATION:4\n"
	key := `#EXT-X-KEY:METHOD=AES-128,URI="https://keys.example/k",IV=0x1A` + "\n"
	for name, c := range map[string]struct {
		data   []byte
		master bool
	}{
		"a key before each segment": {fill(media, key+"a.ts\n"), false},
		"keys alone":                {fill(media, key), false},
		"one tag of many attributes": {[]byte(media + "#EXT-X-KEY:METHOD=AES-128" + func() string {
			var b strings.Builder
			for i := 0; b.Len() < size-64; i++ {
				fmt.Fprintf(&b, ",A%d=1", i)
			}
			return b.String()
		}()), false},
		"variants": {fill("#EXTM3U\n", "#EXT-X-STREAM-INF:BANDWIDTH=1\nv.m3u8\n"), true},
		"audio groups": {[]byte("#EXTM3U\n" + func() string {
			var b strings.Builder
			for i := 0; b.Len() < size-64; i++ {
				fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"g%d\",URI=\"a.m3u8\"\n", i)
			}
			return b.String()
		}()), true},
	} {
		var kept int
		allocated := memtest.Allocated(func() {
			if c.master {
				m := ParseMaster(c.data, playlistBase)
				kept = len(m.Variants) + len(m.SeparateAudio)
			} else {
				kept = len(ParseMedia(c.data, playlistBase).Segments)
			}
		})
		if allocated > 12 || kept > MaxSegments {
			t.Errorf("%s: %.0f MiB allocated, %d kept", name, allocated, kept)
		}
	}
	// What is kept is as before: a variant past the bound and the
	// attributes past theirs are passed over, and a key repeated is one.
	m := ParseMaster(fill("#EXTM3U\n", "#EXT-X-STREAM-INF:BANDWIDTH=1\nv.m3u8\n"), playlistBase)
	if len(m.Variants) != maxVariants {
		t.Errorf("%d variants kept", len(m.Variants))
	}
	pl := ParseMedia(fill(media, key+"a.ts\n"), playlistBase)
	if first, last := pl.Segments[0], pl.Segments[len(pl.Segments)-1]; first.Key != last.Key || first.Key.URI != "https://keys.example/k" || first.Key.IV[15] != 0x1a {
		t.Errorf("keys: %+v, %+v", first.Key, last.Key)
	}
	if a := attributes(strings.Repeat("A=1,", 100) + "URI=x"); len(a) != 1 {
		t.Errorf("%d attributes read", len(a))
	}
}
