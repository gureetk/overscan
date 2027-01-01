// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"bytes"
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/streamprofile"
)

// tools returns the paths of ffmpeg and ffprobe, skipping the test without
// them.
func tools(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg:", err)
	}
	ffprobe, err = exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe:", err)
	}
	return ffmpeg, ffprobe
}

// run runs a program with a time limit and returns what it wrote.
func run(t *testing.T, program string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %s: %v: %s", filepath.Base(program), strings.Join(args, " "), err, stderr.String())
	}
	return out
}

// TestConvertWithFFmpeg makes a file with a DTS track and a stereo AAC one,
// serves it over HTTP with ranges, as the hub does, and converts it from a
// time with what Decide and Args say.
func TestConvertWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "film.mkv")
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25:duration=12",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12",
		"-map", "0:v", "-map", "1:a", "-map", "1:a",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "50", "-bf", "2",
		"-c:a:0", "dca", "-strict", "-2", "-ac:a:0", "6", "-c:a:1", "aac", "-ac:a:1", "2",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fre", src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, src)
	}))
	defer srv.Close()
	input := srv.URL + "/in/film"

	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(input)...))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.Summary(), "matroska: h264 320x180 8-bit; sound dts 6ch eng, aac 2ch fre") || info.Duration < 11 {
		t.Fatalf("probed %s, %v s", info.Summary(), info.Duration)
	}
	plan := Decide(info, MAG322)
	if !plan.Convert || plan.Why != "its sound (dts)" || len(plan.Tracks) != 2 || !plan.Tracks[0].Convert || plan.Tracks[1].Convert {
		t.Fatalf("Decide = %+v", plan)
	}

	// Asked for 5 s in, the stream starts at the picture before: the test
	// pattern has one every 2 s. The file's clocks start a few milliseconds
	// before its start, for the AAC track's priming, with some versions of
	// ffmpeg (21 ms with 6.1), and not before it with others, so the
	// picture is at 4 s from where they start. Its video has B-frames,
	// which make ffmpeg seek a little earlier than asked.
	if math.Abs(info.Start) > 0.1 {
		t.Fatalf("file starts at %v on its clocks", info.Start)
	}
	want := 4 - info.Start
	at, ok := info.ParseKeyframe(run(t, ffprobe, info.KeyframeArgs(input, plan.Video, 5)...))
	if !ok || math.Abs(at-want) > 1e-6 {
		t.Fatalf("keyframe at %v, %v; want %v", at, ok, want)
	}
	out := filepath.Join(dir, "out.ts")
	stream := run(t, ffmpeg, plan.Args(input, at)...)
	if err := os.WriteFile(out, stream, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ParseProbe(run(t, ffprobe, "-hide_banner", "-loglevel", "error", "-show_format", "-show_streams", "-print_format", "json", out))
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != "mpegts" || !strings.HasPrefix(got.Summary(), "mpegts: h264 320x180 8-bit; sound ac3 6ch eng, aac 2ch fre") {
		t.Errorf("made %s", got.Summary())
	}
	if got.Duration < 7.9 || got.Duration > 8.1 {
		t.Errorf("made %v s, want the 8 s from the picture at %v s", got.Duration, want)
	}
}

// TestWhitelist checks that ffprobe and ffmpeg refuse a "file" that is a
// playlist, which would have them fetch other addresses.
func TestWhitelist(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	fetched := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/in/film" {
			fetched <- r.URL.Path
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXTINF:10,\n/elsewhere.ts\n#EXT-X-ENDLIST\n"))
	}))
	defer srv.Close()
	input := srv.URL + "/in/film"
	for _, c := range []struct {
		program string
		args    []string
	}{
		{ffprobe, ProbeArgs(input)},
		{ffmpeg, Plan{Video: 0}.Args(input, 0)},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := exec.CommandContext(ctx, c.program, c.args...).CombinedOutput()
		cancel()
		if err == nil {
			t.Errorf("%s took a playlist: %s", filepath.Base(c.program), out)
		}
	}
	select {
	case p := <-fetched:
		t.Errorf("a playlist made them fetch %s", p)
	default:
	}
}

// hdrTags is the filter that tags a test picture as high dynamic range:
// BT.2020 with PQ.
const hdrTags = "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc"

// TestEncodeWithFFmpeg makes a file of HDR video at 10 bits, which a box
// that plays no H.265 cannot play, and transcodes it from a time with what
// EncodePlan and Args say: to H.264 at 8 bits, mapped to the standard
// dynamic range where ffmpeg has the filters to, starting at the very time
// asked.
func TestEncodeWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	if !strings.Contains(string(run(t, ffmpeg, "-hide_banner", "-encoders")), " libx265 ") {
		t.Skip("ffmpeg has no libx265 to make the test file with")
	}
	filters := string(run(t, ffmpeg, "-hide_banner", "-filters"))
	toneMap := strings.Contains(filters, " zscale ") && strings.Contains(filters, " tonemap ")
	dir := t.TempDir()
	src := filepath.Join(dir, "film.mkv")
	// The pictures carry the colour tags, which newer ffmpeg gives the
	// encoder in place of its own options, and x265 writes them into the
	// video too.
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=4,"+hdrTags,
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=4",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le",
		"-x265-params", "log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc",
		"-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc",
		"-c:a", "aac", src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, src)
	}))
	defer srv.Close()
	input := srv.URL + "/in/film"

	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(input)...))
	if err != nil {
		t.Fatal(err)
	}
	if v := info.First(Video); v == nil || v.Describe() != "hevc 640x360 10-bit HDR" || v.FrameRate != 25 {
		t.Fatalf("probed %s", info.Summary())
	}
	noHEVC := MAG322.With(map[string]bool{"video:hevc": false}, "")
	if plan := Decide(info, noHEVC); plan.VideoNote == "" || plan.Convert {
		t.Fatalf("Decide = %+v", plan)
	}
	plan := EncodePlan(info, noHEVC, toneMap)
	if !plan.Encode || plan.Width != 640 || plan.Height != 360 || plan.ToneMap != toneMap {
		t.Fatalf("EncodePlan = %+v", plan)
	}
	out := filepath.Join(dir, "out.ts")
	if err := os.WriteFile(out, run(t, ffmpeg, plan.Args(input, 1.5)...), 0o600); err != nil {
		t.Fatal(err)
	}
	probed := run(t, ffprobe, "-hide_banner", "-loglevel", "error", "-show_format", "-show_streams", "-print_format", "json", out)
	got, err := ParseProbe(probed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Summary(), "mpegts: h264 640x360 8-bit; sound ac3 1ch") {
		t.Errorf("made %s", got.Summary())
	}
	if toneMap && !strings.Contains(string(probed), `"color_transfer": "bt709"`) {
		t.Errorf("tone-mapped video is not tagged BT.709: %s", probed)
	}
	// From 1.5 s exactly, not from the picture before: 2.5 s are left.
	if got.Duration < 2.4 || got.Duration > 2.6 {
		t.Errorf("made %v s, want the 2.5 s from 1.5 s", got.Duration)
	}
}

// A title set to be transcoded always with a profile (D150): HEVC at 50
// pictures a second, which the box plays, is made H.264 at most 576 lines
// and 25 pictures a second, with AAC in stereo, from the time asked.
func TestProfileWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	if !strings.Contains(string(run(t, ffmpeg, "-hide_banner", "-encoders")), " libx265 ") {
		t.Skip("ffmpeg has no libx265 to make the test file with")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "film.mkv")
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=50:duration=4",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=4",
		"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error",
		"-c:a", "ac3", "-ac", "6", src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, src)
	}))
	defer srv.Close()
	input := srv.URL + "/in/film"
	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(input)...))
	if err != nil {
		t.Fatal(err)
	}
	if plan := Decide(info, MAG322); plan.Convert || plan.VideoNote != "" {
		t.Fatalf("the box plays it as it is: %+v", plan)
	}
	small, err := streamprofile.Check(streamprofile.Profile{Name: "small", MaxLines: 576, Quality: streamprofile.Low,
		FrameRate: streamprofile.RateAtMost})
	if err != nil {
		t.Fatal(err)
	}
	plan := ProfilePlan(info, MAG322, small, false)
	if !plan.Encode || plan.Width != 1024 || plan.Height != 576 || plan.Profile.Name != "small" ||
		plan.Why != "its setting (always, with small)" || len(plan.Tracks) != 1 || !plan.Tracks[0].Convert {
		t.Fatalf("ProfilePlan = %+v", plan)
	}
	out := filepath.Join(dir, "out.ts")
	if err := os.WriteFile(out, run(t, ffmpeg, plan.Args(input, 1)...), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ParseProbe(run(t, ffprobe, "-hide_banner", "-loglevel", "error", "-show_format", "-show_streams", "-print_format", "json", out))
	if err != nil {
		t.Fatal(err)
	}
	if v := got.First(Video); v == nil || v.Codec != "h264" || v.Width != 1024 || v.Height != 576 || v.FrameRate != 25 {
		t.Errorf("made %s", got.Summary())
	}
	if a := got.First(Audio); a == nil || a.Codec != "aac" || a.Channels != 2 {
		t.Errorf("made %s", got.Summary())
	}
	if got.Duration < 2.9 || got.Duration > 3.1 {
		t.Errorf("made %v s, want the 3 s from 1 s", got.Duration)
	}
}

// A 4K HDR10 film through the profile of 4K at 10 bits keeps its size, its
// bits, its curve and its colours, also at the constant rate at which a
// player seeks in it, and through that of 8 bits is SDR (D206).
func TestTenBitFilmWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	if exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=320x240,format=yuv420p10le", "-frames:v", "1",
		"-c:v", "libx265", "-pix_fmt", "+yuv420p10le", "-f", "null", "-").Run() != nil {
		t.Skip("no libx265 at 10 bits")
	}
	filters := string(run(t, ffmpeg, "-hide_banner", "-filters"))
	canMap := strings.Contains(filters, " zscale ") && strings.Contains(filters, " tonemap ")
	dir := t.TempDir()
	src := filepath.Join(dir, "film.mkv")
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=3840x2160:rate=24:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=1",
		"-vf", "format=yuv420p10le,setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv",
		"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-c:a", "aac", src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, src)
	}))
	defer srv.Close()
	input := srv.URL + "/in/film"
	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(input)...))
	if err != nil {
		t.Fatal(err)
	}
	if v := info.First(Video); v == nil || v.HDR != HDRPQ || v.BitDepth != 10 {
		t.Fatalf("the film is %s", info.Summary())
	}
	for _, c := range []struct {
		profile string
		bits    int
		hdr     string
	}{{"hevc-4k-10bit", 10, HDRPQ}, {"hevc-4k", 8, ""}} {
		if c.hdr == "" && !canMap {
			t.Logf("%s: no zscale to map HDR with", c.profile)
			continue
		}
		prof, _ := streamprofile.Find(c.profile)
		plan := ProfilePlan(info, Player, prof.AsMade(), canMap)
		if !plan.MakeSeekable(info) {
			t.Fatalf("%s: not seekable", c.profile)
		}
		out := filepath.Join(dir, c.profile+".ts")
		if err := os.WriteFile(out, run(t, ffmpeg, plan.Args(input, 0)...), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ParseProbe(run(t, ffprobe, "-hide_banner", "-loglevel", "error", "-show_format", "-show_streams", "-print_format", "json", out))
		if err != nil {
			t.Fatal(err)
		}
		if v := got.First(Video); v == nil || v.Codec != "hevc" || v.Width != 3840 || v.Height != 2160 || v.BitDepth != c.bits || v.HDR != c.hdr {
			t.Errorf("%s: made %s, %+v", c.profile, got.Summary(), got.First(Video))
		}
	}
}

// A transcode that players seek in by bytes (D151): from the start, its
// length is what SeekableLength says, padding aside, and the stream made
// from a byte's time has the pictures that the stream from the start has
// at that byte, at the same times, if not the same bytes.
func TestSeekableWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "film.mkv")
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=25:duration=12",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", "-ac", "6", src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, src)
	}))
	defer srv.Close()
	input := srv.URL + "/in/film"
	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(input)...))
	if err != nil {
		t.Fatal(err)
	}
	small, err := streamprofile.Check(streamprofile.Profile{Name: "small", MaxLines: 576, Quality: streamprofile.Low,
		Sound: streamprofile.SoundCopy})
	if err != nil {
		t.Fatal(err)
	}
	plan := ProfilePlan(info, Player, small, false)
	if !plan.MakeSeekable(info) {
		t.Fatalf("not seekable: %+v", plan)
	}
	// 2000 kbit/s for 576 lines, and 448 for the Dolby Digital that the
	// copied 5.1 sound becomes.
	if plan.Profile.MaxKbps != 2000 || !plan.Tracks[0].Convert || plan.Muxrate != ((2000+448)*115/100+64)*1000 {
		t.Fatalf("MakeSeekable = %+v", plan)
	}
	whole := run(t, ffmpeg, plan.Args(input, 0)...)
	length := plan.SeekableLength(info.Duration)
	if n := int64(len(whole)); n > length+int64(plan.Muxrate/8/10) || n < length-int64(plan.Muxrate/8/10) {
		t.Errorf("made %d bytes, want within a tenth of a second of the %d that it says", n, length)
	}
	if tail := plan.SeekableTail(info.Duration); tail%188 != 0 || length-tail < int64(2*plan.Muxrate/8) || length-tail > int64(2*plan.Muxrate/8)+188 {
		t.Errorf("SeekableTail = %d of %d", tail, length)
	}
	firstPTS := func(b []byte) float64 {
		t.Helper()
		path := filepath.Join(dir, "piece.ts")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		out := run(t, ffprobe, "-v", "quiet", "-select_streams", "v:0", "-show_entries", "packet=pts_time", "-of", "csv=p=0", path)
		for line := range strings.Lines(string(out)) {
			if v, err := strconv.ParseFloat(strings.Trim(strings.TrimSpace(line), ","), 64); err == nil {
				return v
			}
		}
		t.Fatalf("no picture in %d bytes", len(b))
		return 0
	}
	start := firstPTS(whole[:256<<10])
	for _, at := range []float64{4, 8} {
		offset := int64(at*float64(plan.Muxrate)/8) / 188 * 188
		if got := plan.SeekableTime(offset); math.Abs(got-at) > 0.01 {
			t.Errorf("SeekableTime(%d) = %v, want %v", offset, got, at)
		}
		inWhole := firstPTS(whole[offset : offset+256<<10])
		made := run(t, ffmpeg, plan.Args(input, plan.SeekableTime(offset))...)
		fromThere := firstPTS(made[:256<<10])
		if math.Abs(inWhole-(start+at)) > 0.5 || math.Abs(fromThere-(start+at)) > 0.5 {
			t.Errorf("at %v s: the whole stream has %v, the stream from there %v, want about %v", at, inWhole, fromThere, start+at)
		}
		if n := int64(len(made)); n > length-offset+int64(plan.Muxrate/8/10) {
			t.Errorf("from %v s: %d bytes, more than the %d left", at, n, length-offset)
		}
	}
}

// A film that was filmed upright is transcoded to the shape that it is shown
// in, with square pixels.
func TestUprightWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	if !strings.Contains(string(run(t, ffmpeg, "-hide_banner", "-h", "full")), "-display_rotation") {
		t.Skip("ffmpeg cannot make the test file")
	}
	dir := t.TempDir()
	flat, src := filepath.Join(dir, "flat.mp4"), filepath.Join(dir, "upright.mp4")
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", flat)
	run(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin", "-display_rotation", "90", "-i", flat, "-c", "copy", src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, src) }))
	defer srv.Close()
	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(srv.URL+"/in/film")...))
	if err != nil {
		t.Fatal(err)
	}
	plan := EncodePlan(info, MAG322, false)
	out := filepath.Join(dir, "out.ts")
	if err := os.WriteFile(out, run(t, ffmpeg, plan.Args(srv.URL+"/in/film", 0)...), 0o600); err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(run(t, ffprobe, "-hide_banner", "-loglevel", "error", "-select_streams", "v",
		"-show_entries", "stream=width,height,sample_aspect_ratio", "-of", "csv=p=0", out)))
	if len(got) == 0 || got[0] != "360,640,1:1" {
		t.Errorf("made %v, want 360 by 640 with square pixels", got)
	}
}

// A film that begins with whole pictures and goes on with interlaced ones,
// as some recordings and discs do, is deinterlaced from there on, though
// ffprobe goes by its start and says that it is not interlaced.
func TestFilmThatTurnsInterlacedWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "film.ts")
	var film []byte
	for _, part := range [][]string{
		{"testsrc2=size=720x576:rate=25:duration=3", "null"},
		{"testsrc2=size=720x576:rate=50:duration=3", "interlace=scan=tff:lowpass=0,setfield=tff"},
	} {
		args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", part[0], "-vf", part[1],
			"-c:v", "mpeg2video", "-b:v", "6M"}
		if part[1] != "null" {
			args = append(args, "-flags", "+ildct+ilme")
		}
		film = append(film, run(t, ffmpeg, append(args, "-output_ts_offset", strconv.Itoa(3*min(len(film), 1)), "-f", "mpegts", "pipe:1")...)...)
	}
	if err := os.WriteFile(src, film, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, src) }))
	defer srv.Close()
	info, err := ParseProbe(run(t, ffprobe, ProbeArgs(srv.URL+"/in/film")...))
	if err != nil {
		t.Fatal(err)
	}
	if v := info.First(Video); v == nil || v.Interlaced {
		t.Fatalf("ffprobe says of the film: %+v", v)
	}
	made, err := streamprofile.Check(streamprofile.Profile{Name: "made", Deinterlace: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, plan := range map[string]Plan{"needed": EncodePlan(info, MAG322, false), "always": ProfilePlan(info, MAG322, made, false)} {
		out := filepath.Join(dir, name+".ts")
		if err := os.WriteFile(out, run(t, ffmpeg, plan.Args(srv.URL+"/in/film", 0)...), 0o600); err != nil {
			t.Fatal(err)
		}
		if combed := combedPictures(t, ffmpeg, out); combed > 15 {
			t.Errorf("%s: %d pictures have comb lines", name, combed)
		}
	}
	if combed := combedPictures(t, ffmpeg, src); combed < 50 {
		t.Errorf("the film itself has only %d pictures with comb lines, which shows nothing", combed)
	}
}

// combedPictures counts the pictures of a file that look interlaced, from its
// 79th on, where TestFilmThatTurnsInterlacedWithFFmpeg's film is interlaced.
func combedPictures(t *testing.T, ffmpeg, file string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-i", file, "-vf", "trim=start_frame=78,idet", "-an", "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("idet: %v: %s", err, out)
	}
	n := 0
	for _, m := range regexp.MustCompile(`Multi frame detection: TFF:\s*(\d+) BFF:\s*(\d+)`).FindAllStringSubmatch(string(out), -1) {
		tff, _ := strconv.Atoi(m[1])
		bff, _ := strconv.Atoi(m[2])
		n = max(n, tff+bff)
	}
	return n
}
