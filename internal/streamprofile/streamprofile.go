// SPDX-License-Identifier: AGPL-3.0-or-later

// Package streamprofile holds the output profiles (D110): how the hub sends
// a live channel to a device or a player, as its source sends it, or made
// anew by the hub's ffmpeg, for a device that cannot play what a source
// sends or a network too slow for it. Some are fixed: three as they have
// been since D110, and those for HEVC and 4K since D206. The administrator
// makes the others, of a codec, a largest size, a quality, a frame rate,
// deinterlacing, the dynamic range, the bits a colour sample and the sound
// (D147, D206).
package streamprofile

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/streaminfo"
)

// Source is the profile that sends a channel as its source sends it.
const Source = "source"

// The codecs of profiles that the administrator makes.
const (
	H264 = "h264"
	HEVC = "hevc"
)

// The qualities of profiles that the administrator makes.
const (
	High   = "high"
	Medium = "medium"
	Low    = "low"
)

// The frame rates of profiles that the administrator makes: as the source
// sends it, which makes a picture of each field of an interlaced picture,
// or at most 30 pictures a second, which makes one of each frame and
// halves a faster progressive rate.
const (
	RateSource = "source"
	RateAtMost = "30"
)

// The sound of profiles that the administrator makes: the first sound
// track as AAC in stereo or as Dolby Digital in up to 5.1, or every sound
// track as the source sends it.
const (
	SoundAAC  = "aac"
	SoundAC3  = "ac3"
	SoundCopy = "copy"
)

// Lines are the largest sizes that a profile the administrator makes can
// have, in lines; 0 keeps the source's.
var Lines = []int{0, 2160, 1440, 1080, 720, 576}

// SizeName names a largest size for people: 4K for 2160 lines, and such as
// 1080p for the others.
func SizeName(lines int) string {
	if lines == 2160 {
		return "4K"
	}
	return strconv.Itoa(lines) + "p"
}

// Limits on a profile that the administrator makes.
const (
	MinKbps = 500
	MaxKbps = 40000
	maxName = 40
)

// Profile is an output profile.
type Profile struct {
	Name  string // as the store and the API know it
	Label string // as the admin offers it

	// For the fixed profiles that transcode (D110): the largest picture,
	// in pixels, and libx264's quality, its limit on the rate, the buffer
	// that the limit is kept over, and the level up to 30 pictures a
	// second (level).
	Width, Height int
	CRF           int
	MaxRate       string
	BufSize       string
	Level         string

	// KeepVideo is set for a profile that makes the first sound track AAC
	// in stereo and leaves the picture as its source sends it: BrowserSound
	// alone, which no one chooses.
	KeepVideo bool

	// Made is set for a profile that the administrator made (D147), whose
	// settings follow. The fixed profiles of D206 have the same settings,
	// without Made; those of D110 have none of them.
	Made bool
	// Codec is H264 or HEVC.
	Codec string
	// MaxLines is its largest size, in lines: one of Lines, or 0 for the
	// source's. A picture is never made larger than the source's.
	MaxLines int
	// Quality is High, Medium or Low.
	Quality string
	// MaxKbps is the highest bit rate of its video, in kbit/s; 0 for none.
	MaxKbps int
	// FrameRate is RateSource or RateAtMost.
	FrameRate string
	// Deinterlace says that an interlaced picture is deinterlaced.
	Deinterlace bool
	// ToneMap says that an HDR picture is made SDR, which only graphics
	// do for live channels: in software, a live HDR picture keeps its
	// dynamic range.
	ToneMap bool
	// TenBit says that its picture has 10 bits a colour sample, as HDR is
	// made for, and not 8. Only HEVC's can: few devices play H.264 at 10
	// bits.
	TenBit bool
	// Sound is SoundAAC, SoundAC3 or SoundCopy.
	Sound string
}

// Profiles are the fixed output profiles, in the order that the admin
// offers them.
var Profiles = []Profile{
	{Name: Source, Label: "As the source sends it"},
	{Name: "h264-720p", Label: "H.264, up to 720p", Width: 1280, Height: 720, CRF: 23, MaxRate: "3M", BufSize: "6M", Level: "4.0"},
	{Name: "h264-1080p", Label: "H.264, up to 1080p", Width: 1920, Height: 1080, CRF: 21, MaxRate: "6M", BufSize: "12M", Level: "4.1"},
	{Name: "hevc-1080p", Label: "HEVC, up to 1080p", Codec: HEVC, MaxLines: 1080, Quality: High, MaxKbps: 5000,
		FrameRate: RateSource, Deinterlace: true, ToneMap: true, Sound: SoundAAC},
	{Name: "hevc-4k", Label: "HEVC, up to 4K", Codec: HEVC, MaxLines: 2160, Quality: High, MaxKbps: 16000,
		FrameRate: RateSource, Deinterlace: true, ToneMap: true, Sound: SoundAAC},
	{Name: "hevc-4k-10bit", Label: "HEVC at 10 bits, up to 4K, HDR kept", Codec: HEVC, MaxLines: 2160, Quality: High, MaxKbps: 16000,
		FrameRate: RateSource, Deinterlace: true, TenBit: true, Sound: SoundAAC},
}

// The profiles through which a web browser gets a channel in the admin
// (D201), where it cannot play what the source sends. Every browser that
// plays HLS by itself plays H.264 with AAC.
var (
	// BrowserSound keeps the picture, for a channel in H.264 whose sound is
	// not AAC: it costs the server next to nothing.
	BrowserSound = Profile{Name: "browser-sound", Label: "The picture as the source sends it, with AAC in stereo", KeepVideo: true}
	// Browser makes both, at 720p, which is enough for a look at a channel.
	Browser = Profiles[1]
)

// GivesWay reports whether a fixed profile gives way to one that the
// administrator made with the same name: those of D206 do, since a
// household may have had a profile of its own by that name before.
func GivesWay(name string) bool {
	p, fixed := Find(name)
	return fixed && p.Codec != ""
}

// Offered returns the profiles that a server has, in the order that forms
// offer them: the fixed ones, without those that give way to one of made,
// and then made, those that the administrator made.
func Offered(made []Profile) []Profile {
	out := make([]Profile, 0, len(Profiles)+len(made))
	for _, p := range Profiles {
		if !GivesWay(p.Name) || !slices.ContainsFunc(made, func(m Profile) bool { return m.Name == p.Name }) {
			out = append(out, p)
		}
	}
	return append(out, made...)
}

// Find returns the fixed profile with a name. One that GivesWay is not the
// one that a server uses where the administrator made another of that name,
// which the store knows.
func Find(name string) (Profile, bool) {
	for _, p := range Profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

// Transcodes reports whether the profile makes the stream anew.
func (p Profile) Transcodes() bool { return p.Width > 0 || p.Made || p.Codec != "" || p.KeepVideo }

// VideoCodec returns the codec that the profile makes, "" for one that does
// not transcode, or that keeps the picture.
func (p Profile) VideoCodec() string {
	switch {
	case p.KeepVideo:
		return ""
	case p.Made || p.Codec != "":
		return p.Codec
	case p.Transcodes():
		return H264
	}
	return ""
}

// Encoder returns the name of the ffmpeg encoder that the profile needs in
// software: libx264 or libx265; "" for one that does not transcode.
func (p Profile) Encoder() string {
	switch p.VideoCodec() {
	case H264:
		return "libx264"
	case HEVC:
		return "libx265"
	}
	return ""
}

// Needs says what ffmpeg needs to make the profile in software, for the
// log: its encoder, and for a 10-bit profile one that makes 10 bits.
func (p Profile) Needs() string {
	if p.TenBit {
		return p.Encoder() + " at 10 bits"
	}
	return p.Encoder()
}

// reserved are the words that settings use beside profiles' names, which a
// profile the administrator makes cannot have, nor a fixed profile's name.
var reserved = []string{"never", "always", "as-needed", "as_needed", "none", "default"}

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// Error is what is wrong with a profile, which the administrator can put
// right.
type Error struct{ Text string }

func (e *Error) Error() string { return e.Text }

func bad(format string, args ...any) error { return &Error{fmt.Sprintf(format, args...)} }

// CheckName checks the name of a profile that the administrator makes:
// lower-case letters, digits and hyphens, at most 40, not a fixed
// profile's name or a word that settings use.
func CheckName(name string) error {
	switch {
	case name == "":
		return bad("Give the profile a name.")
	case len(name) > maxName:
		return bad("A profile's name has at most %d characters.", maxName)
	case !nameRE.MatchString(name):
		return bad("A profile's name has lower-case letters, digits and hyphens, such as living-room, and starts and ends with a letter or a digit.")
	case slices.Contains(reserved, name) || isFixed(name):
		return bad("%s is a name that Overscan uses itself; choose another.", name)
	}
	return nil
}

func isFixed(name string) bool {
	_, fixed := Find(name)
	return fixed
}

// CheckChange checks a profile that the administrator changes, which was
// named was, as Check does. It may keep a name that a fixed profile got
// later and gives way with.
func CheckChange(was string, p Profile) (Profile, error) {
	if p.Name == was && GivesWay(was) {
		return check(p)
	}
	return Check(p)
}

// Check checks a profile that the administrator makes, and fills in what
// it leaves out: H.264, the source's size, medium quality, the source's
// frame rate and AAC in stereo.
func Check(p Profile) (Profile, error) {
	if err := CheckName(p.Name); err != nil {
		return Profile{}, err
	}
	return check(p)
}

// check is Check, without the name.
func check(p Profile) (Profile, error) {
	p.Made = true
	p.Label = p.Name
	p.Width, p.Height, p.CRF, p.MaxRate, p.BufSize, p.Level = 0, 0, 0, "", "", ""
	if p.Codec == "" {
		p.Codec = H264
	}
	if p.Quality == "" {
		p.Quality = Medium
	}
	if p.FrameRate == "" {
		p.FrameRate = RateSource
	}
	if p.Sound == "" {
		p.Sound = SoundAAC
	}
	switch {
	case p.Codec != H264 && p.Codec != HEVC:
		return Profile{}, bad("A profile's codec is h264 or hevc.")
	case !slices.Contains(Lines, p.MaxLines):
		return Profile{}, bad("A profile's largest size is 2160, 1440, 1080, 720 or 576 lines, or 0 for the source's.")
	case p.TenBit && p.Codec != HEVC:
		return Profile{}, bad("A 10-bit profile's codec is HEVC: few devices play H.264 at 10 bits.")
	case p.Quality != High && p.Quality != Medium && p.Quality != Low:
		return Profile{}, bad("A profile's quality is high, medium or low.")
	case p.MaxKbps != 0 && (p.MaxKbps < MinKbps || p.MaxKbps > MaxKbps):
		return Profile{}, bad("A profile's highest bit rate is from %d to %d kbit/s, or 0 for none.", MinKbps, MaxKbps)
	case p.FrameRate != RateSource && p.FrameRate != RateAtMost:
		return Profile{}, bad("A profile's frame rate is source or 30.")
	case p.Sound != SoundAAC && p.Sound != SoundAC3 && p.Sound != SoundCopy:
		return Profile{}, bad("A profile's sound is aac, ac3 or copy.")
	}
	return p, nil
}

// width returns the width that fits a 16:9 picture of the profile's
// largest size.
func (p Profile) width() int { return widthOf(p.MaxLines) }

// Describe says what a profile makes, such as "HEVC, up to 1080p, high
// quality, at most 8 Mbit/s, at most 30 pictures a second, AAC in stereo".
func (p Profile) Describe() string {
	if !p.Made {
		if !p.Transcodes() {
			return "as the source sends it"
		}
		return p.Label + ", with AAC in stereo"
	}
	parts := []string{map[string]string{H264: "H.264", HEVC: "HEVC"}[p.Codec]}
	if p.TenBit {
		parts[0] += " at 10 bits"
	}
	if p.MaxLines > 0 {
		parts = append(parts, "up to "+SizeName(p.MaxLines))
	} else {
		parts = append(parts, "at the source's size")
	}
	parts = append(parts, p.Quality+" quality")
	if p.MaxKbps > 0 {
		parts = append(parts, "at most "+kbps(p.MaxKbps))
	}
	if p.FrameRate == RateAtMost {
		parts = append(parts, "at most 30 pictures a second")
	}
	if !p.Deinterlace {
		parts = append(parts, "not deinterlaced")
	}
	if !p.ToneMap {
		parts = append(parts, "HDR kept")
	}
	parts = append(parts, map[string]string{SoundAAC: "AAC in stereo", SoundAC3: "Dolby Digital", SoundCopy: "its sound as the source sends it"}[p.Sound])
	return strings.Join(parts, ", ")
}

// kbps writes a bit rate for people, such as "8 Mbit/s" or "1.5 Mbit/s".
func kbps(n int) string {
	if n%1000 == 0 {
		return strconv.Itoa(n/1000) + " Mbit/s"
	}
	if n >= 1000 {
		return strconv.FormatFloat(float64(n)/1000, 'f', -1, 64) + " Mbit/s"
	}
	return strconv.Itoa(n) + " kbit/s"
}

// crf is the constant rate factor of a quality: libx264's, or libx265's,
// whose scale gives about the same picture at about 4 more.
func (p Profile) crf() int {
	n := map[string]int{High: 20, Medium: 23, Low: 27}[p.Quality]
	if p.Codec == HEVC {
		n += 4
	}
	return n
}

// Args returns ffmpeg's arguments to transcode a live stream to the
// profile: MPEG-TS from standard input, with pipes the only protocol
// allowed, as stream repair reads it (D57), and MPEG-TS on standard output.
//
// d is what is known of the stream: of a picture that is known not to be
// interlaced, a picture of each frame is made (DeinterlaceFilter), and the
// picture's size and rate pick a fixed profile's level.
//
// A fixed profile (D110) deinterlaces its first video track where it is
// interlaced, scales it down to fit the profile's size, never up, and
// makes H.264 of it with libx264, with a picture that starts anew every two
// seconds, so that a player can start soon; it makes its first sound track
// AAC in stereo. A profile that the administrator made, and a fixed one of
// D206, does as its settings say (madeArgs).
func (p Profile) Args(d streaminfo.Details) []string {
	if p.Made || p.Codec != "" {
		return p.madeArgs(d.Progressive())
	}
	if p.KeepVideo {
		return []string{
			"-hide_banner", "-nostdin", "-nostats", "-loglevel", "warning",
			"-protocol_whitelist", "pipe",
			"-fflags", "+genpts",
			"-analyzeduration", "2000000", "-probesize", "4000000",
			"-f", "mpegts", "-i", "pipe:0",
			"-map", "0:v:0?", "-map", "0:a:0?",
			"-c:v", "copy", "-c:a", "aac", "-b:a", "128k", "-ac", "2",
			"-max_interleave_delta", "2000000",
			"-f", "mpegts", "pipe:1",
		}
	}
	deinterlace := "bwdif=deint=interlaced" // a picture of each field
	if d.Progressive() {
		deinterlace = DeinterlaceFilter(false)
	}
	fit := "scale=w='min(" + strconv.Itoa(p.Width) + ",iw)':h='min(" + strconv.Itoa(p.Height) + ",ih)'" +
		":force_original_aspect_ratio=decrease:force_divisible_by=2"
	return []string{
		"-hide_banner", "-nostdin", "-nostats", "-loglevel", "warning",
		"-protocol_whitelist", "pipe",
		"-fflags", "+genpts",
		"-analyzeduration", "2000000", "-probesize", "4000000",
		"-f", "mpegts", "-i", "pipe:0",
		"-map", "0:v:0?", "-map", "0:a:0?",
		"-vf", deinterlace + "," + fit + ",format=yuv420p",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", strconv.Itoa(p.CRF),
		"-maxrate", p.MaxRate, "-bufsize", p.BufSize, "-profile:v", "high", "-level:v", p.level(d),
		"-force_key_frames", "expr:gte(t,n_forced*2)",
		"-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-max_interleave_delta", "2000000",
		"-f", "mpegts", "pipe:1",
	}
}

// level returns the H.264 level that a fixed profile marks its picture with:
// the profile's, or 4.2 for a picture of more than 720 lines that is known
// to come out at more than 30 pictures a second, which level 4.1 does not
// allow (D110). An interlaced one comes out at a picture of each field.
func (p Profile) level(d streaminfo.Details) string {
	if p.Height > 720 && d.Height > 720 && (d.Interlaced || d.FrameRate > 30.5) {
		return "4.2"
	}
	return p.Level
}

// HalfFast is the fps filter's rate that keeps a rate of up to 30 pictures
// a second and halves a faster one, so that 50 becomes 25 and 59.94
// becomes 29.97: every second picture, evenly.
const HalfFast = "fps=fps='if(gt(source_fps,30),source_fps/2,source_fps)'"

// DeinterlaceFilter returns the filter that deinterlaces in software where a
// picture is interlaced, making a picture of each field, or of each frame.
// With a picture of each field, it says that it makes twice as many as it is
// given, also of a video that is not interlaced and that it leaves as it is.
// The transcode then names a rate, and a level for it, that it does not
// have. What is known not to be interlaced gets a picture of each frame
// instead, which leaves its rate as it is, and still deinterlaces it should
// it become interlaced, as some films and channels do.
func DeinterlaceFilter(eachField bool) string {
	if eachField {
		return "bwdif=mode=send_field:deint=interlaced"
	}
	return "bwdif=mode=send_frame:deint=interlaced"
}

// VideoFilter returns the filters that a profile that the administrator
// made runs on the pictures in software: deinterlacing where a picture is
// interlaced, a picture of each field, or of each frame where progressive
// says that it is known not to be interlaced; the frame rate
// kept to at most 30 a second, steadily, where it says so; the picture
// scaled down to fit its largest size, never up; and 4:2:0, at 8 bits or
// at 10 (PixelFormat).
func (p Profile) VideoFilter(progressive bool) string {
	var f []string
	if p.Deinterlace {
		f = append(f, DeinterlaceFilter(!progressive && p.FrameRate != RateAtMost))
	}
	if p.FrameRate == RateAtMost {
		f = append(f, HalfFast)
	}
	if w := p.width(); w > 0 {
		f = append(f, "scale=w='min("+strconv.Itoa(w)+",iw)':h='min("+strconv.Itoa(p.MaxLines)+",ih)'"+
			":force_original_aspect_ratio=decrease:force_divisible_by=2")
	}
	return strings.Join(append(f, "format="+p.PixelFormat()), ",")
}

// PixelFormat is ffmpeg's name of the pictures that the profile makes in
// software: 4:2:0, at 8 bits or at 10.
func (p Profile) PixelFormat() string {
	if p.TenBit {
		return "yuv420p10le"
	}
	return "yuv420p"
}

// UploadFormat is ffmpeg's name of the pictures on the graphics that the
// profile's are made of: 4:2:0, at 8 bits or at 10.
func (p Profile) UploadFormat() string {
	if p.TenBit {
		return "p010"
	}
	return "nv12"
}

// madeArgs returns ffmpeg's arguments for a profile that the administrator
// made: its first video track through VideoFilter, made H.264 with
// libx264 or HEVC with libx265 at its quality, capped at its highest bit
// rate if it has one, with a picture that starts anew every two seconds;
// and its sound as it says.
func (p Profile) madeArgs(progressive bool) []string {
	args := []string{
		"-hide_banner", "-nostdin", "-nostats", "-loglevel", "warning",
		"-protocol_whitelist", "pipe",
		"-fflags", "+genpts",
		"-analyzeduration", "2000000", "-probesize", "4000000",
		"-f", "mpegts", "-i", "pipe:0",
		"-map", "0:v:0?",
	}
	if p.Sound == SoundCopy {
		args = append(args, "-map", "0:a?")
	} else {
		args = append(args, "-map", "0:a:0?")
	}
	args = append(append(args, "-vf", p.VideoFilter(progressive)), p.SoftwareVideo()...)
	args = append(args, "-force_key_frames", "expr:gte(t,n_forced*2)")
	return append(args, p.soundArgs()...)
}
