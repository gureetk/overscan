// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hlscut"
	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/streamprofile"
	"overscan.gureet.ca/internal/tsinfo"
	"overscan.gureet.ca/internal/tsjoin"
)

// clockRate is the rate of timestamps.
const clockRate = 90000

// small is a profile that the administrator made: H.264 at 576 lines, low
// quality, AAC.
var small = streamprofile.Profile{Name: "small", Made: true, Codec: streamprofile.H264, MaxLines: 576,
	Quality: streamprofile.Low, FrameRate: streamprofile.RateSource, Deinterlace: true, Sound: streamprofile.SoundAAC}

func TestNewForm(t *testing.T) {
	for _, c := range []struct {
		p     streamprofile.Profile
		rate  string
		want  string
		sound string
	}{
		{small, Rate25, "1024x576 25", streamprofile.SoundAAC},
		{streamprofile.Profiles[1], "", "1280x720 23.976", streamprofile.SoundAAC},
		{streamprofile.Profile{Name: "big", Made: true, Codec: streamprofile.HEVC, Quality: streamprofile.High,
			Sound: streamprofile.SoundCopy}, Rate30, "1920x1080 29.97", streamprofile.SoundAAC},
		{streamprofile.Profile{Name: "ac3", Made: true, Codec: streamprofile.H264, MaxLines: 720,
			Quality: streamprofile.High, Sound: streamprofile.SoundAC3}, Rate24, "1280x720 23.976", streamprofile.SoundAC3},
		{streamprofile.Profiles[5], Rate25, "3840x2160 25", streamprofile.SoundAAC},
	} {
		f := NewForm(c.p, c.rate)
		if got := f.Size() + " " + f.Rate; got != c.want || f.Profile.Sound != c.sound {
			t.Errorf("NewForm(%s, %q) = %s with %s, want %s with %s", c.p.Name, c.rate, got, f.Profile.Sound, c.want, c.sound)
		}
	}
}

func TestProgrammeArgs(t *testing.T) {
	f := NewForm(small, Rate25)
	info := media.Info{Streams: []media.Stream{
		{Index: 0, Type: media.Video, Codec: "h264", Width: 1920, Height: 1080},
		{Index: 1, Type: media.Audio, Codec: "ac3", Channels: 6},
		{Index: 2, Type: media.Audio, Codec: "aac", Channels: 2, Default: true},
	}}
	got := strings.Join(f.Args(Programme{Input: "http://127.0.0.1:1/in/x", From: 61.5, Length: 1200, Info: info}), " ")
	want := "-hide_banner -loglevel warning -protocol_whitelist http,tcp -format_whitelist matroska,mov,avi,mpegts,mpeg,asf,flv,ogg " +
		"-nostdin -nostats -ss 61.500 -i http://127.0.0.1:1/in/x -map 0:0 " +
		"-vf bwdif=mode=send_frame:deint=interlaced,fps=25,scale=w='trunc(ih*dar/2)*2':h=ih,setsar=1," +
		"scale=w=1024:h=576:force_original_aspect_ratio=decrease:force_divisible_by=2," +
		"pad=w=1024:h=576:x=(ow-iw)/2:y=(oh-ih)/2:color=black,setsar=1,format=yuv420p " +
		"-c:v libx264 -preset veryfast -crf 27 -profile:v high -force_key_frames expr:gte(t,n_forced*2) " +
		"-map 0:2 -af aresample=async=1:first_pts=0 -c:a aac -b:a 128k -ac 2 -ar 48000 " +
		"-t 1200.000 -max_muxing_queue_size 4096 -pes_payload_size 0 -f mpegts pipe:1"
	if got != want {
		t.Errorf("Args() =\n%s\nwant\n%s", got, want)
	}

	// Without sound, silence; HDR mapped where ffmpeg can; on the graphics.
	info = media.Info{Streams: []media.Stream{{Index: 0, Type: media.Video, Codec: "hevc", HDR: media.HDRPQ}}}
	hw := &streamprofile.Hardware{Device: "/dev/dri/renderD128", LowPower: true, ICQ: true}
	got = strings.Join(f.Args(Programme{Input: "http://127.0.0.1:1/in/y", Length: 30, Info: info, ToneMap: true, Hardware: hw}), " ")
	for _, part := range []string{
		"-init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -i http://127.0.0.1:1/in/y",
		"zscale=t=linear:npl=100:p=bt709,format=gbrpf32le,tonemap=tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv,pad=",
		"setsar=1,format=nv12,hwupload -c:v h264_vaapi -profile:v high -low_power 1 -rc_mode ICQ -global_quality 29",
		"-color_primaries bt709 -color_trc bt709 -colorspace bt709",
		"-filter_complex anullsrc=r=48000:cl=stereo[s] -map [s] -shortest -c:a aac",
	} {
		if !strings.Contains(got, part) {
			t.Errorf("Args() =\n%s\nlacks\n%s", got, part)
		}
	}
	if strings.Contains(got, "-ss") {
		t.Error("a programme from its start seeks")
	}
}

func TestCardArgs(t *testing.T) {
	f := NewForm(small, Rate24)
	got := strings.Join(f.Card("/var/lib/overscan/cards/3.png", 42.5, nil), " ")
	want := "-hide_banner -loglevel warning -nostdin -nostats -protocol_whitelist file -format_whitelist image2 " +
		"-f image2 -pattern_type none -loop 1 -framerate 24000/1001 -i /var/lib/overscan/cards/3.png " +
		"-filter_complex anullsrc=r=48000:cl=stereo[s] -map 0:v:0 " +
		"-vf bwdif=mode=send_frame:deint=interlaced,fps=24000/1001,scale=w='trunc(ih*dar/2)*2':h=ih,setsar=1," +
		"scale=w=1024:h=576:force_original_aspect_ratio=decrease:force_divisible_by=2," +
		"pad=w=1024:h=576:x=(ow-iw)/2:y=(oh-ih)/2:color=black,setsar=1,format=yuv420p " +
		"-c:v libx264 -preset veryfast -crf 27 -profile:v high -force_key_frames expr:gte(t,n_forced*2) " +
		"-map [s] -c:a aac -b:a 128k -ac 2 -ar 48000 " +
		"-t 42.500 -max_muxing_queue_size 4096 -pes_payload_size 0 -f mpegts pipe:1"
	if got != want {
		t.Errorf("Card() =\n%s\nwant\n%s", got, want)
	}
}

// tool returns the path of an ffmpeg program, skipping the test without it.
func tool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skip("no " + name + " in PATH")
	}
	return path
}

// clip makes a test clip with ffmpeg's own pictures and sound.
func clip(t *testing.T, ffmpeg, dir, name string, args ...string) string {
	t.Helper()
	out := filepath.Join(dir, name)
	cmd := exec.Command(ffmpeg, append(append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...), out)...)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making %s: %v\n%s", name, err, b)
	}
	return out
}

// probe reads what ffprobe finds in a file at an address, as the hub has
// it read.
func probe(t *testing.T, ffprobe, file string) media.Info {
	t.Helper()
	b, err := exec.Command(ffprobe, media.ProbeArgs(file)...).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", file, err)
	}
	info, err := media.ParseProbe(b)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// TestProgrammesJoinWithFFmpeg makes programmes of three files that differ
// in size, frame rate, pixel shape and sound, and the card between them,
// with ffmpeg in one form, joins them, and plays the stream as a player
// would: it must hold one form, with a clock and counters that run on.
func TestProgrammesJoinWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tool(t, "ffmpeg"), tool(t, "ffprobe")
	dir := t.TempDir()
	files := []string{
		clip(t, ffmpeg, dir, "quiet-harbour.mkv", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=24000/1001:d=8",
			"-f", "lavfi", "-i", "sine=f=440:r=44100:d=8", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest"),
		clip(t, ffmpeg, dir, "long-field.mp4", "-f", "lavfi", "-i", "testsrc=s=1280x720:r=25:d=6",
			"-f", "lavfi", "-i", "sine=f=660:r=48000:d=6", "-ac", "6", "-c:v", "libx264", "-preset", "ultrafast",
			"-c:a", "aac", "-shortest"),
		clip(t, ffmpeg, dir, "old-reel.ts", "-f", "lavfi", "-i", "smptebars=s=720x576:r=25:d=6",
			"-vf", "setsar=16/15", "-c:v", "mpeg2video", "-q:v", "4"),
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	form := NewForm(small, Rate25)

	card := filepath.Join(dir, "card.png")
	img := image.NewRGBA(image.Rect(0, 0, form.Width, form.Height))
	for i := range img.Pix {
		img.Pix[i] = []byte{0x10, 0x14, 0x18, 0xff}[i%4]
	}
	img.Set(10, 10, color.White)
	var pngData bytes.Buffer
	png.Encode(&pngData, img)
	os.WriteFile(card, pngData.Bytes(), 0o600)

	type piece struct {
		at   time.Duration
		args []string
	}
	pieces := []piece{
		{0, form.Args(Programme{Input: srv.URL + "/" + filepath.Base(files[0]), From: 2, Length: 3, Info: probe(t, ffprobe, srv.URL+"/"+filepath.Base(files[0]))})},
		{3 * time.Second, form.Args(Programme{Input: srv.URL + "/" + filepath.Base(files[1]), Length: 3, Info: probe(t, ffprobe, srv.URL+"/"+filepath.Base(files[1]))})},
		{6 * time.Second, form.Card(card, 2, nil)},
		{8 * time.Second, form.Args(Programme{Input: srv.URL + "/" + filepath.Base(files[2]), From: 1, Length: 3, Info: probe(t, ffprobe, srv.URL+"/"+filepath.Base(files[2]))})},
	}
	var joined bytes.Buffer
	start := time.Now()
	j := tsjoin.New(context.Background(), &joined, tsjoin.Options{Start: start,
		Now: func() time.Time { return start.Add(time.Hour) }})
	for i, p := range pieces {
		j.Piece(p.at)
		cmd := exec.Command(ffmpeg, p.args...)
		cmd.Stdout = j
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("piece %d: %v\n%s", i, err, stderr.String())
		}
		if err := j.End(); err != nil {
			t.Fatalf("piece %d: %v", i, err)
		}
	}
	if r := j.Reached(); r < 10900*time.Millisecond || r > 11100*time.Millisecond {
		t.Errorf("the stream reached %v, want about 11s", r)
	}

	// tsinfo: no packet lost, no clock that goes back, about 11 s.
	a := tsinfo.New(func() time.Duration { return 0 })
	a.Write(joined.Bytes())
	rep := a.Report()
	if !rep.TS || rep.Lost != 0 || rep.SyncLosses != 0 || rep.Discontinuities != 0 {
		t.Errorf("tsinfo: ts %v, lost %d, sync losses %d, discontinuities %d", rep.TS, rep.Lost, rep.SyncLosses, rep.Discontinuities)
	}
	if rep.Clock == nil || len(rep.Clock.Jumps) != 0 || rep.Clock.Covered < 10500*time.Millisecond {
		t.Errorf("tsinfo's clock: %+v", rep.Clock)
	}
	if len(rep.Streams) != 2 || rep.Streams[0].Codec != "H.264" || rep.Streams[1].Codec != "AAC" {
		t.Errorf("streams %+v, want H.264 and AAC", rep.Streams)
	}

	// ffprobe: one size, one frame rate, one sound layout, and every
	// stream's timestamps rising.
	out := filepath.Join(dir, "joined.ts")
	os.WriteFile(out, joined.Bytes(), 0o600)
	b, err := exec.Command(ffprobe, "-v", "error", "-show_entries",
		"stream=codec_name,width,height,r_frame_rate,sample_rate,channels:packet=stream_index,pts,dts",
		"-of", "json", out).Output()
	if err != nil {
		t.Fatal(err)
	}
	var probed struct {
		Streams []struct {
			Codec      string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			Rate       string `json:"r_frame_rate"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
		Packets []struct {
			Stream int    `json:"stream_index"`
			PTS    *int64 `json:"pts"`
			DTS    *int64 `json:"dts"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(b, &probed); err != nil {
		t.Fatal(err)
	}
	if len(probed.Streams) != 2 {
		t.Fatalf("ffprobe found %d streams, want 2", len(probed.Streams))
	}
	v, s := probed.Streams[0], probed.Streams[1]
	if v.Width != 1024 || v.Height != 576 || v.Rate != "25/1" || s.SampleRate != "48000" || s.Channels != 2 {
		t.Errorf("form %dx%d at %s, sound %s Hz in %d channels; want 1024x576 at 25/1, 48000 Hz in 2",
			v.Width, v.Height, v.Rate, s.SampleRate, s.Channels)
	}
	// Every stream's timestamps rise. Pictures follow each other a frame
	// apart (3600 at 25 a second), or two where the change of frame rate
	// leaves one out at a programme's end. Sound frames (1920 at 48 kHz)
	// follow each other within a frame where a programme's
	// sound meets the next's; where silence meets sound, a few tenths of a
	// second of silence can be left out, since ffmpeg packs silence many
	// frames to a PES packet.
	last := map[int]int64{}
	most := map[int]int64{}
	for i, p := range probed.Packets {
		ts := p.DTS
		if ts == nil {
			ts = p.PTS
		}
		if ts == nil {
			continue
		}
		if was, ok := last[p.Stream]; ok {
			if *ts <= was {
				t.Fatalf("packet %d of stream %d at %d after %d", i, p.Stream, *ts, was)
			}
			step := *ts - was
			most[p.Stream] = max(most[p.Stream], step)
			if p.Stream == 1 && step > 2*1920 && (*ts < 7*clockRate || *ts > 11*clockRate) {
				t.Errorf("sound frames %d apart at %.3f s, where programmes' sound meets", step, float64(*ts)/clockRate)
			}
		}
		last[p.Stream] = *ts
	}
	if most[0] > 7200 || most[1] > 30000 {
		t.Errorf("the longest steps are %d between pictures and %d between sound frames, want at most 7200 and 30000",
			most[0], most[1])
	}

	// ffmpeg as a player decodes it all without an error.
	var stderr bytes.Buffer
	cmd := exec.Command(ffmpeg, "-hide_banner", "-nostdin", "-v", "error", "-i", out, "-f", "null", "-")
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || stderr.Len() > 0 {
		t.Errorf("ffmpeg as a player: %v\n%s", err, stderr.String())
	}

	// HLS cut from it, as from a channel's buffer: segments from
	// keyframes, with no discontinuity, covering the stream.
	var segs []hlscut.Segment
	c := hlscut.New(4*time.Second, 10*time.Second, func(s hlscut.Segment) { segs = append(segs, s) })
	c.Write(0, joined.Bytes())
	var total time.Duration
	for i, s := range segs {
		if !s.Key || s.Discontinuity {
			t.Errorf("segment %d: key %v, discontinuity %v", i, s.Key, s.Discontinuity)
		}
		total += s.Duration
	}
	if len(segs) < 2 || total < 7*time.Second {
		t.Errorf("%d segments of %v in all, want at least 2 of 7s", len(segs), total)
	}
	t.Logf("joined %d bytes, %d segments, reached %v; %s", joined.Len(), len(segs), j.Reached(),
		strconv.Itoa(len(probed.Packets))+" packets")
}

// A channel whose profile is at 10 bits has one form all the same: its
// programmes, in SDR or HDR, and its card are HEVC at 10 bits in SDR (D206).
func TestTenBitFormWithFFmpeg(t *testing.T) {
	ffmpeg, ffprobe := tool(t, "ffmpeg"), tool(t, "ffprobe")
	if exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=320x240,format=yuv420p10le", "-frames:v", "1",
		"-c:v", "libx265", "-pix_fmt", "+yuv420p10le", "-f", "null", "-").Run() != nil {
		t.Skip("no libx265 at 10 bits")
	}
	filters, err := exec.Command(ffmpeg, "-hide_banner", "-filters").Output()
	if err != nil {
		t.Fatal(err)
	}
	canMap := strings.Contains(string(filters), " zscale ") && strings.Contains(string(filters), " tonemap ")
	dir := t.TempDir()
	plain := clip(t, ffmpeg, dir, "plain.mkv", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=25:d=1", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p")
	high := clip(t, ffmpeg, dir, "high.mkv", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=25:d=1", "-vf",
		"format=yuv420p10le,setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv",
		"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error")
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	p, err := streamprofile.Check(streamprofile.Profile{Name: "ten", Codec: streamprofile.HEVC, MaxLines: 576, TenBit: true})
	if err != nil {
		t.Fatal(err)
	}
	form := NewForm(p, Rate25)
	card := filepath.Join(dir, "card.png")
	var pngData bytes.Buffer
	png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, form.Width, form.Height)))
	os.WriteFile(card, pngData.Bytes(), 0o600)
	runs := map[string][]string{"card": form.Card(card, 1, nil)}
	for _, path := range []string{plain, high} {
		if path == high && !canMap {
			continue
		}
		in := srv.URL + "/" + filepath.Base(path)
		info := probe(t, ffprobe, in)
		if v := info.First(media.Video); path == high && (v == nil || v.HDR != media.HDRPQ) {
			t.Fatalf("the clip in HDR is %s", info.Summary())
		}
		runs[filepath.Base(path)] = form.Args(Programme{Input: in, Length: 1, Info: info, ToneMap: canMap})
	}
	for name, args := range runs {
		out, err := exec.Command(ffmpeg, args...).Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		path := filepath.Join(dir, "out.ts")
		os.WriteFile(path, out, 0o600)
		data, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v", "-show_streams", "-show_format", "-of", "json", path).Output()
		if err != nil {
			t.Fatal(err)
		}
		info, err := media.ParseProbe(data)
		if err != nil {
			t.Fatal(err)
		}
		if v := info.First(media.Video); v == nil || v.Codec != "hevc" || v.BitDepth != 10 || v.HDR != "" || v.Width != 1024 || v.Height != 576 {
			t.Errorf("%s: made %+v", name, v)
		}
	}
}
