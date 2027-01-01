// SPDX-License-Identifier: AGPL-3.0-or-later

// Package playout lays out and plays the channels of the household's own
// (D157, D158): what each plays when, on a clock, and how ffmpeg makes each
// programme, in the channel's one form.
//
// Written from ffmpeg's manual: reading a file from a time, its scale, pad,
// fps, bwdif, zscale and tonemap filters, its anullsrc source, its encoders
// and its MPEG-TS muxer.
package playout

import (
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/streamprofile"
)

// The frame rates that a channel can have (D161): 23.976, the rate of most
// films and series, 25 and 29.97.
const (
	Rate24 = "23.976"
	Rate25 = "25"
	Rate30 = "29.97"
)

// Rates are the frame rates that a channel can have, its default first.
var Rates = []string{Rate24, Rate25, Rate30}

// ValidRate reports whether r is one of Rates.
func ValidRate(r string) bool {
	for _, x := range Rates {
		if x == r {
			return true
		}
	}
	return false
}

// ffmpegRate returns a rate as ffmpeg takes it.
func ffmpegRate(r string) string {
	switch r {
	case Rate24:
		return "24000/1001"
	case Rate30:
		return "30000/1001"
	}
	return "25"
}

// Form is the one form of a channel's stream, through every programme
// (D158): its picture's size and frame rate, and the profile that makes its
// video and its sound.
type Form struct {
	Width, Height int
	Rate          string // Rate24, Rate25 or Rate30
	// Profile makes its video, as the administrator made it: a fixed
	// profile as made (streamprofile.Profile.AsMade). Its sound is AAC in
	// stereo, or Dolby Digital in 5.1.
	Profile streamprofile.Profile
}

// NewForm returns the form of a channel whose profile is p and frame rate
// rate: its picture of the profile's largest size as 16:9, or 1080 lines
// where the profile keeps the source's; its sound AAC in stereo unless the
// profile says Dolby Digital, since a channel's sound keeps one layout.
func NewForm(p streamprofile.Profile, rate string) Form {
	m := p.AsMade()
	w, h := m.Box()
	if w == 0 {
		w, h = 1920, 1080
	}
	if m.Sound != streamprofile.SoundAC3 {
		m.Sound = streamprofile.SoundAAC
	}
	if !ValidRate(rate) {
		rate = Rate24
	}
	return Form{Width: w, Height: h, Rate: rate, Profile: m}
}

// Size returns the form's size, as 1280x720.
func (f Form) Size() string { return strconv.Itoa(f.Width) + "x" + strconv.Itoa(f.Height) }

// Programme is a stretch of a file to make in a channel's form.
type Programme struct {
	// Input is where ffmpeg reads the file: an address of the hub's own.
	Input string
	// From is where in the file it starts, and Length how long it lasts,
	// in seconds.
	From, Length float64
	// Info is what the file holds.
	Info media.Info
	// ToneMap says that this server's ffmpeg maps a high dynamic range to
	// the standard one, with zscale and tonemap.
	ToneMap bool
	// Hardware, if not nil, has the graphics encode it (D148).
	Hardware *streamprofile.Hardware
}

// Args returns ffmpeg's arguments to make a programme's stretch in the
// form, as MPEG-TS on standard output: its first video, its sound track
// that plays first, or silence where it has none, in the form's size,
// frame rate and sound, from its time for its length.
func (f Form) Args(p Programme) []string {
	args := append(media.Common("warning"), "-nostdin", "-nostats")
	if p.Hardware != nil {
		args = append(args, "-init_hw_device", "vaapi=va:"+p.Hardware.Device, "-filter_hw_device", "va")
	}
	if p.From > 0 {
		args = append(args, "-ss", media.Seconds(p.From))
	}
	args = append(args, "-i", p.Input)
	video := p.Info.First(media.Video)
	sound := p.Info.FirstSound()
	vIndex := "0:v:0"
	if video != nil {
		vIndex = "0:" + strconv.Itoa(video.Index)
	}
	hdr := video != nil && video.HDR != "" && p.ToneMap
	args = append(args, "-map", vIndex, "-vf", f.pictures(hdr, p.Hardware != nil))
	args = append(args, f.video(p.Hardware)...)
	if hdr {
		args = append(args, "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709")
	}
	if sound != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(sound.Index), "-af", "aresample=async=1:first_pts=0")
	} else {
		args = append(args, "-filter_complex", f.silence()+"[s]", "-map", "[s]", "-shortest")
	}
	return append(append(args, f.sound()...), f.output(p.Length)...)
}

// Card returns ffmpeg's arguments to make the card for length seconds, in
// the form, from picture, a PNG file of the form's size that the hub drew:
// the channel's logo on a plain ground, with silence (D158).
func (f Form) Card(picture string, length float64, hw *streamprofile.Hardware) []string {
	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-nostats"}
	if hw != nil {
		args = append(args, "-init_hw_device", "vaapi=va:"+hw.Device, "-filter_hw_device", "va")
	}
	args = append(args, "-protocol_whitelist", "file", "-format_whitelist", "image2",
		"-f", "image2", "-pattern_type", "none", "-loop", "1", "-framerate", ffmpegRate(f.Rate), "-i", picture,
		"-filter_complex", f.silence()+"[s]",
		"-map", "0:v:0", "-vf", f.pictures(false, hw != nil))
	args = append(args, f.video(hw)...)
	args = append(args, "-map", "[s]")
	return append(append(args, f.sound()...), f.output(length)...)
}

// pictures returns the filters that put the pictures in the form:
// deinterlaced where they are interlaced, at the form's frame rate, their
// pixels made square, scaled to fit the form's size, up or down, keeping
// their shape, HDR mapped to SDR where hdr says, set in black bars, and
// 4:2:0 at the profile's 8 or 10 bits, uploaded to the graphics where hw
// says.
func (f Form) pictures(hdr, hw bool) string {
	w, h := strconv.Itoa(f.Width), strconv.Itoa(f.Height)
	parts := []string{
		"bwdif=mode=send_frame:deint=interlaced",
		"fps=" + ffmpegRate(f.Rate),
		"scale=w='trunc(ih*dar/2)*2':h=ih",
		"setsar=1",
		"scale=w=" + w + ":h=" + h + ":force_original_aspect_ratio=decrease:force_divisible_by=2",
	}
	if hdr {
		parts = append(parts, "zscale=t=linear:npl=100:p=bt709", "format=gbrpf32le",
			"tonemap=tonemap=hable:desat=0", "zscale=t=bt709:m=bt709:r=tv")
	}
	parts = append(parts, "pad=w="+w+":h="+h+":x=(ow-iw)/2:y=(oh-ih)/2:color=black", "setsar=1")
	if hw {
		parts = append(parts, "format="+f.Profile.UploadFormat(), "hwupload")
	} else {
		parts = append(parts, "format="+f.Profile.PixelFormat())
	}
	return strings.Join(parts, ",")
}

// video returns the arguments of the form's video encoder: the profile's,
// in software or on the graphics, with a picture that starts anew every
// two seconds.
func (f Form) video(hw *streamprofile.Hardware) []string {
	var args []string
	if hw != nil {
		args = f.Profile.HardwareVideo(*hw)
	} else {
		args = f.Profile.SoftwareVideo()
	}
	return append(args, "-force_key_frames", "expr:gte(t,n_forced*2)")
}

// silence is the filter that makes the form's silence.
func (f Form) silence() string {
	if f.Profile.Sound == streamprofile.SoundAC3 {
		return "anullsrc=r=48000:cl=5.1"
	}
	return "anullsrc=r=48000:cl=stereo"
}

// sound returns the arguments of the form's sound: AAC in stereo at 128
// kbit/s, or Dolby Digital in 5.1 at 384 kbit/s, at 48 kHz.
func (f Form) sound() []string {
	if f.Profile.Sound == streamprofile.SoundAC3 {
		return []string{"-c:a", "ac3", "-b:a", "384k", "-ac", "6", "-ar", "48000"}
	}
	return []string{"-c:a", "aac", "-b:a", "128k", "-ac", "2", "-ar", "48000"}
}

// output returns the arguments that end a run: its length, and MPEG-TS on
// standard output with each sound frame in a PES packet of its own, so
// that the joiner can leave out a single frame where two programmes meet.
func (f Form) output(length float64) []string {
	return []string{"-t", media.Seconds(length), "-max_muxing_queue_size", "4096",
		"-pes_payload_size", "0", "-f", "mpegts", "pipe:1"}
}
