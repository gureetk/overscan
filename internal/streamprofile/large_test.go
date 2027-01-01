// SPDX-License-Identifier: AGPL-3.0-or-later

package streamprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/streaminfo"
)

// A fixed profile of D206 gives way to one of the administrator's with its
// name, which keeps the name, and which no other can take; those of D110
// never do.
func TestGivesWay(t *testing.T) {
	for name, want := range map[string]bool{Source: false, "h264-720p": false, "h264-1080p": false,
		"hevc-1080p": true, "hevc-4k": true, "hevc-4k-10bit": true, "kitchen": false} {
		if got := GivesWay(name); got != want {
			t.Errorf("GivesWay(%q) = %v", name, got)
		}
		if _, fixed := Find(name); fixed {
			if CheckName(name) == nil {
				t.Errorf("a new profile can be named %q", name)
			}
			if _, err := CheckChange("kitchen", Profile{Name: name}); err == nil {
				t.Errorf("a profile can be renamed %q", name)
			}
			if _, err := CheckChange(name, Profile{Name: name}); (err == nil) != want {
				t.Errorf("a profile that is named %q keeps it: %v", name, err)
			}
		}
	}
	names := func(ps []Profile) (out []string) {
		for _, p := range ps {
			out = append(out, p.Name)
		}
		return out
	}
	fixed := []string{"source", "h264-720p", "h264-1080p", "hevc-1080p", "hevc-4k", "hevc-4k-10bit"}
	if got := names(Offered(nil)); !slices.Equal(got, fixed) {
		t.Errorf("offered %v", got)
	}
	mine := []Profile{{Name: "hevc-1080p", Made: true, Codec: H264}, {Name: "kitchen", Made: true, Codec: H264}}
	if got, want := names(Offered(mine)), []string{"source", "h264-720p", "h264-1080p", "hevc-4k", "hevc-4k-10bit", "hevc-1080p", "kitchen"}; !slices.Equal(got, want) {
		t.Errorf("offered %v, want %v", got, want)
	}
}

// What profiles of a large size, and at 10 bits, ask of ffmpeg, in software
// and on the graphics.
func TestLargeAndTenBitArgs(t *testing.T) {
	check := func(p Profile) Profile {
		t.Helper()
		p, err := Check(p)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	find := func(name string) Profile {
		p, _ := Find(name)
		return p
	}
	for _, c := range []struct {
		p        Profile
		describe string
		software []string
		graphics []string
		absent   []string
	}{
		{find("hevc-1080p"), "HEVC, up to 1080p, with AAC in stereo",
			[]string{"scale=w='min(1920,iw)':h='min(1080,ih)'", ",format=yuv420p ", "-c:v libx265 -preset veryfast -crf 24 -profile:v main -x265-params log-level=error ",
				"-maxrate 5000k -bufsize 10000k ", "-c:a aac -b:a 128k -ac 2 "},
			[]string{"scale_vaapi=w='min(1920,iw)'", ":format=nv12 ", "-c:v hevc_vaapi -profile:v main -rc_mode VBR -b:v 3750k -maxrate 5000k "},
			[]string{"high-tier", "main10", "p010"}},
		{find("hevc-4k"), "HEVC, up to 4K, with AAC in stereo",
			[]string{"scale=w='min(3840,iw)':h='min(2160,ih)'", ",format=yuv420p ", "-profile:v main -x265-params log-level=error:high-tier=0 ", "-maxrate 16000k -bufsize 32000k "},
			[]string{"scale_vaapi=w='min(3840,iw)':h='min(2160,ih)'", ":format=nv12 ", "-c:v hevc_vaapi -profile:v main "}, []string{"main10", "p010", "yuv420p10le"}},
		{find("hevc-4k-10bit"), "HEVC at 10 bits, up to 4K, HDR kept, with AAC in stereo",
			[]string{"scale=w='min(3840,iw)'", ",format=yuv420p10le ", "-profile:v main10 -x265-params log-level=error:high-tier=0 "},
			[]string{":format=p010 ", "-c:v hevc_vaapi -profile:v main10 "}, []string{"nv12", "yuv420p ", "-profile:v main "}},
		{check(Profile{Name: "a", MaxLines: 1440, Quality: High, MaxKbps: 20000, ToneMap: true}), "H.264, up to 1440p, high quality, at most 20 Mbit/s, not deinterlaced, AAC in stereo",
			[]string{"scale=w='min(2560,iw)':h='min(1440,ih)'", "-c:v libx264 -preset veryfast -crf 20 -profile:v high -maxrate 20000k -bufsize 40000k "},
			[]string{"scale_vaapi=w='min(2560,iw)':h='min(1440,ih)'", "-c:v h264_vaapi -profile:v high "}, []string{"high-tier"}},
		// The buffer of a high cap stays within what level 5.1 allows.
		{check(Profile{Name: "b", Codec: HEVC, MaxLines: 2160, MaxKbps: 30000, TenBit: true, ToneMap: true}), "HEVC at 10 bits, up to 4K, medium quality, at most 30 Mbit/s, not deinterlaced, AAC in stereo",
			[]string{"-maxrate 30000k -bufsize 40000k "}, []string{"-maxrate 30000k -bufsize 60000k "}, nil},
		// A profile made before D206 keeps its arguments.
		{check(Profile{Name: "c", Codec: HEVC, MaxKbps: 30000, ToneMap: true}), "HEVC, at the source's size, medium quality, at most 30 Mbit/s, not deinterlaced, AAC in stereo",
			[]string{"-vf format=yuv420p -c:v libx265 -preset veryfast -crf 27 -profile:v main -x265-params log-level=error -maxrate 30000k -bufsize 60000k "}, nil, []string{"high-tier"}},
	} {
		if got := c.p.Describe(); got != c.describe {
			t.Errorf("%s: %q, want %q", c.p.Name, got, c.describe)
		}
		soft := strings.Join(c.p.Args(streaminfo.Details{}), " ")
		hard := strings.Join(c.p.HardwareArgs(Hardware{Device: "/dev/dri/renderD128", VBR: true, Filters: true, Decode: true, Rate: true}), " ")
		for _, w := range c.software {
			if !strings.Contains(soft, w) {
				t.Errorf("%s: %q not in %s", c.p.Name, w, soft)
			}
		}
		for _, w := range c.graphics {
			if !strings.Contains(hard, w) {
				t.Errorf("%s: %q not in %s", c.p.Name, w, hard)
			}
		}
		for _, a := range c.absent {
			if strings.Contains(soft, a) || strings.Contains(hard, a) {
				t.Errorf("%s: %q in %s\nor %s", c.p.Name, a, soft, hard)
			}
		}
	}

	// The graphics get 10-bit pictures from the filters in software too, and
	// what they map to SDR.
	p := find("hevc-4k-10bit")
	p.ToneMap = true
	for _, c := range []struct {
		hw   Hardware
		want string
	}{
		{Hardware{}, ":force_divisible_by=2,format=p010,hwupload"},
		{Hardware{Filters: true}, "format=p010,hwupload,deinterlace_vaapi=rate=field:auto=1,scale_vaapi=w='min(3840,iw)':h='min(2160,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2:format=p010"},
		{Hardware{Filters: true, Decode: true, ToneMap: true}, "deinterlace_vaapi=rate=field:auto=1," + ToneMapVAAPI + ",scale_vaapi=w='min(3840,iw)':h='min(2160,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2:format=p010"},
	} {
		if got := p.HardwareFilter(c.hw); !strings.HasSuffix(got, c.want) {
			t.Errorf("with %+v: %s, want %s", c.hw, got, c.want)
		}
	}

	if _, err := Check(Profile{Name: "a", Codec: H264, TenBit: true}); err == nil || !strings.Contains(err.Error(), "HEVC") {
		t.Errorf("H.264 at 10 bits: %v", err)
	}
	if got := p.Needs(); got != "libx265 at 10 bits" {
		t.Errorf("needs %q", got)
	}
}

// made is what ffprobe and ffmpeg say of a transcode's picture.
type made struct {
	Codec     string `json:"codec_name"`
	Profile   string `json:"profile"`
	Level     int    `json:"level"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Pixels    string `json:"pix_fmt"`
	Transfer  string `json:"color_transfer"`
	Primaries string `json:"color_primaries"`
	Space     string `json:"color_space"`
}

// With the ffmpeg on this machine, a 4K stream comes out at the size, the
// bits, the level and the tier that each profile promises, and HDR keeps
// its curve and its colours.
func TestLargeAndTenBitWithFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if exec.CommandContext(ctx, ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=320x240,format=yuv420p10le", "-frames:v", "1",
		"-c:v", "libx265", "-pix_fmt", "+yuv420p10le", "-f", "null", "-").Run() != nil {
		t.Skip("no libx265 at 10 bits")
	}
	// A third of a second at 3840×2160, at a rate: in the standard range, in
	// HDR10 and in HLG.
	source := func(rate string, more ...string) []byte {
		t.Helper()
		args := append([]string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=3840x2160:rate=" + rate,
			"-frames:v", "8", "-c:v", "libx265", "-preset", "ultrafast"}, more...)
		out, err := exec.CommandContext(ctx, ffmpeg, append(args, "-f", "mpegts", "pipe:1")...).Output()
		if err != nil {
			t.Fatalf("making a source: %v", err)
		}
		return out
	}
	// The pictures themselves say that they are HDR: ffmpeg 8 goes by them,
	// and not by the encoder's options.
	hdr := func(curve string) []string {
		return []string{"-vf", "format=yuv420p10le,setparams=color_primaries=bt2020:color_trc=" + curve + ":colorspace=bt2020nc:range=tv", "-x265-params", "log-level=error"}
	}
	sdr25, sdr50 := source("25", "-pix_fmt", "yuv420p", "-x265-params", "log-level=error"), source("50", "-pix_fmt", "yuv420p", "-x265-params", "log-level=error")
	pq, hlg := source("25", hdr("smpte2084")...), source("25", hdr("arib-std-b67")...)
	still := streaminfo.Details{Video: "HEVC", Height: 2160, FrameRate: 25}

	full, _ := Find("hevc-1080p")
	large, _ := Find("hevc-4k")
	tenBit, _ := Find("hevc-4k-10bit")
	h264, err := Check(Profile{Name: "h264-1440p", MaxLines: 1440, MaxKbps: 12000})
	if err != nil {
		t.Fatal(err)
	}
	h264Large, err := Check(Profile{Name: "h264-4k", MaxLines: 2160, MaxKbps: 20000})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		p      Profile
		source []byte
		want   made
	}{
		{"1080p", full, sdr25, made{Codec: "hevc", Profile: "Main", Level: 120, Width: 1920, Height: 1080, Pixels: "yuv420p"}},
		{"4K", large, sdr25, made{Codec: "hevc", Profile: "Main", Level: 153, Width: 3840, Height: 2160, Pixels: "yuv420p"}},
		{"4K at 50", large, sdr50, made{Codec: "hevc", Profile: "Main", Level: 153, Width: 3840, Height: 2160, Pixels: "yuv420p"}},
		{"4K at 10 bits", tenBit, sdr25, made{Codec: "hevc", Profile: "Main 10", Level: 153, Width: 3840, Height: 2160, Pixels: "yuv420p10le"}},
		{"HDR10 at 10 bits", tenBit, pq, made{Codec: "hevc", Profile: "Main 10", Level: 153, Width: 3840, Height: 2160, Pixels: "yuv420p10le",
			Transfer: "smpte2084", Primaries: "bt2020", Space: "bt2020nc"}},
		{"HLG at 10 bits", tenBit, hlg, made{Codec: "hevc", Profile: "Main 10", Level: 153, Width: 3840, Height: 2160, Pixels: "yuv420p10le",
			Transfer: "arib-std-b67", Primaries: "bt2020", Space: "bt2020nc"}},
		{"H.264 at 1440p", h264, sdr25, made{Codec: "h264", Profile: "High", Level: 50, Width: 2560, Height: 1440, Pixels: "yuv420p"}},
		{"H.264 at 4K, at 50", h264Large, sdr50, made{Codec: "h264", Profile: "High", Level: 52, Width: 3840, Height: 2160, Pixels: "yuv420p"}},
	} {
		d := still
		if bytes.Equal(c.source, sdr50) {
			d.FrameRate = 50
		}
		cmd := exec.CommandContext(ctx, ffmpeg, c.p.Args(d)...)
		cmd.Stdin = bytes.NewReader(c.source)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v: %s", c.name, err, stderr.String())
		}
		probe := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v", "-show_streams", "-of", "json", "pipe:0")
		probe.Stdin = bytes.NewReader(out)
		data, err := probe.Output()
		if err != nil {
			t.Fatalf("%s: probing: %v", c.name, err)
		}
		var got struct{ Streams []made }
		if err := json.Unmarshal(data, &got); err != nil || len(got.Streams) != 1 {
			t.Fatalf("%s: %s, %v", c.name, data, err)
		}
		if got.Streams[0] != c.want {
			t.Errorf("%s: made %+v, want %+v", c.name, got.Streams[0], c.want)
		}
		if c.want.Codec != "hevc" {
			continue
		}
		// The Main tier, which ffprobe does not say: ffmpeg's trace of the
		// stream's headers does.
		trace := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "trace", "-i", "pipe:0", "-map", "0:v", "-c", "copy",
			"-bsf:v", "trace_headers", "-frames:v", "1", "-f", "null", "-")
		trace.Stdin = bytes.NewReader(out)
		said, err := trace.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: reading its headers: %v", c.name, err)
		}
		tiers := 0
		for line := range strings.Lines(string(said)) {
			if strings.Contains(line, "general_tier_flag") {
				if tiers++; !strings.HasSuffix(strings.TrimSpace(line), "= 0") {
					t.Errorf("%s: not in the Main tier: %s", c.name, line)
				}
			}
		}
		if tiers == 0 {
			t.Errorf("%s: no tier in its headers", c.name)
		}
	}
}
