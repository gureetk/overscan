// SPDX-License-Identifier: AGPL-3.0-or-later

package hlscut

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Streams with B-frames send some pictures before those shown before them,
// so their presentation timestamps go back and forth in the order that the
// packets come; an open group of pictures starts with pictures shown before
// its keyframe. The cutter cuts such streams, as ffmpeg makes them, into
// segments of the lengths it should, with no segment of no length and no
// discontinuity.
func TestCutsStreamsWithBFrames(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg to make the streams with")
	}
	for _, tc := range []struct {
		name     string
		video    []string
		min, max time.Duration
		want     []time.Duration // the segments that end within 12 s
	}{
		{"H.264, closed groups", []string{"-c:v", "libx264", "-preset", "veryfast", "-g", "50", "-bf", "2"},
			4 * time.Second, 10 * time.Second, []time.Duration{4 * time.Second, 4 * time.Second}},
		{"H.264, open groups", []string{"-c:v", "libx264", "-preset", "veryfast", "-g", "50", "-bf", "3",
			"-x264-params", "open-gop=1"}, 4 * time.Second, 10 * time.Second, []time.Duration{4 * time.Second, 4 * time.Second}},
		{"HEVC, as ffmpeg makes it", []string{"-c:v", "libx265", "-preset", "veryfast", "-g", "50", "-x265-params",
			"log-level=error"}, 4 * time.Second, 10 * time.Second, []time.Duration{4 * time.Second, 4 * time.Second}},
		// Keyframes 6 s apart, and segments of at most 5 s: some end
		// before a picture that is not a keyframe, after which come
		// B-frames shown before it.
		{"H.264, keyframes far apart", []string{"-c:v", "libx264", "-preset", "veryfast", "-g", "150", "-bf", "2"},
			4 * time.Second, 5 * time.Second, []time.Duration{5 * time.Second, 5 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "clip.ts")
			args := []string{"-hide_banner", "-loglevel", "error", "-nostdin",
				"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25:duration=12",
				"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12"}
			args = append(append(args, tc.video...), "-pix_fmt", "yuv420p", "-c:a", "aac", "-ac", "2", "-f", "mpegts", path)
			if out, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
				t.Skipf("ffmpeg cannot make this stream: %v\n%s", err, out)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			segs := cutAll(b, tc.min, tc.max, 7*188+5, 64<<10)
			if len(segs) != len(tc.want) {
				t.Fatalf("%d segments, want %d: %v", len(segs), len(tc.want), durations(segs))
			}
			for i, s := range segs {
				if d := s.Duration - tc.want[i]; d < -50*time.Millisecond || d > 50*time.Millisecond {
					t.Errorf("segment %d lasts %v, want %v", i, s.Duration, tc.want[i])
				}
				if s.Discontinuity {
					t.Errorf("segment %d follows a discontinuity", i)
				}
				if i > 0 && segs[i-1].Off+segs[i-1].Len != s.Off {
					t.Errorf("segment %d does not follow the one before", i)
				}
			}
		})
	}
}
