// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"

	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streamprofile"
)

// Output profiles (D110): an account's devices and players, or a device of
// its own, can get live channels made anew by the hub's ffmpeg, at up to a
// size, where they would otherwise get them as their sources send them.
// Such a transcode counts against the number at a time that the
// administrator lets the hub transcode, as a film's does (D73), and a
// stream that cannot have one plays as its source sends it.
//
// What is transcoded (D147): live TV as a whole, a lineup's group and a
// channel each transcode as needed, which leaves it to the device's
// profile; always, with a profile, for a device whose own profile sends
// channels as their sources send them; or never, whatever the device's
// profile. The store says which wins for a stream (PlayableEntry.Transcode).

// Who set the profile that a stream goes through, for the log.
const setByDevice = "device or account"

// outputProfile returns the output profile through which a device or a
// player plays live channels: a player's account's, or a device's own, or
// else its account's. Recordings and checks of a channel get their sources'
// streams.
func (h *Hub) outputProfile(ctx context.Context, deviceID int64) streamprofile.Profile {
	var p streamprofile.Profile
	var err error
	switch {
	case deviceID <= 0:
		return streamprofile.Profile{}
	case IsPlayer(deviceID):
		player, ok := h.PlayerOf(deviceID)
		if !ok {
			return streamprofile.Profile{}
		}
		p, err = h.store.AccountOutputProfile(ctx, player.AccountID)
	default:
		p, err = h.store.OutputProfileOf(ctx, deviceID)
	}
	if err != nil {
		h.log.Error("cannot look up an output profile; the stream plays as its source sends it", "device", deviceID, "error", err)
		return streamprofile.Profile{}
	}
	return p
}

// streamProfile returns the profile through which a device or a player
// plays a lineup entry's stream, and who set it: its device or account,
// or, when the entry's channel, group or live TV says always or never, that
// one (D147). Recordings and checks of a channel get their sources' streams,
// whatever is set.
func (h *Hub) streamProfile(ctx context.Context, deviceID int64, entry store.PlayableEntry) (streamprofile.Profile, string) {
	// A channel of the household's own is made once, in its own form, for
	// every screen (D158).
	if deviceID <= 0 || h.source(entry.SourceID).Own {
		return streamprofile.Profile{}, ""
	}
	own := h.outputProfile(ctx, deviceID)
	switch t := entry.Transcode; {
	case t.Never:
		return streamprofile.Profile{}, entry.TranscodeBy
	case t.Profile != "" && !own.Transcodes():
		p, err := h.store.TranscodeProfile(ctx, t.Profile)
		if err != nil {
			h.log.Error("cannot look up the profile that a channel is transcoded with; it plays as its device's profile says",
				"channel", entry.Name, "profile", t.Profile, "error", err)
			return own, setByDevice
		}
		return p, entry.TranscodeBy
	}
	return own, setByDevice
}

// noteNever logs, when a device's profile would transcode a stream that its
// channel, group or live TV says is never transcoded, that it plays as its
// source sends it.
func (h *Hub) noteNever(ctx context.Context, deviceID int64, entry store.PlayableEntry) {
	if !entry.Transcode.Never || deviceID <= 0 || h.source(entry.SourceID).Own {
		return
	}
	if own := h.outputProfile(ctx, deviceID); own.Transcodes() {
		h.log.Info("a stream plays as its source sends it, since it is never transcoded", "channel", entry.Name,
			"source", h.source(entry.SourceID).Name, "device", deviceID, "profile", own.Name, "set_by", entry.TranscodeBy)
	}
}

// transcodeJobs returns the jobs that transcode s's stream to its profile,
// in the order to try them: on the graphics, where they make its codec
// (D148), then in software, where the hub's ffmpeg has the encoder that it
// needs and the administrator lets the hub transcode. None if the profile
// does not transcode; when it does and there is no way to, the log says
// why, and the stream plays as its source sends it.
func (h *Hub) transcodeJobs(ctx context.Context, s *session) []ffmpegJob {
	if !s.profile.Transcodes() {
		return nil
	}
	if s.profile.KeepVideo {
		if h.ffmpeg == "" {
			return nil
		}
		return []ffmpegJob{h.soundJob(ctx, s)}
	}
	about := []any{"channel", s.channel, "source", h.source(s.sourceID).Name, "device", s.deviceID, "profile", s.profile.Name}
	if s.profileBy != "" {
		about = append(about, "set_by", s.profileBy)
	}
	soft, why, whyAbout := h.softwareJob(ctx, s, about)
	instead := "this one plays as its source sends it"
	if why == "" {
		instead = "this one is transcoded in software"
	}
	jobs := h.gpuJobs(ctx, s, about, instead)
	if why == "" {
		return append(jobs, soft)
	}
	if len(jobs) == 0 {
		h.log.Warn(why, append(about, whyAbout...)...)
	}
	return jobs
}

// soundJob is the job of making the sound of s's stream AAC for a browser,
// with its picture as its source sends it (D201). It counts among the
// streams that ffmpeg repairs, which take as little of the processor.
func (h *Hub) soundJob(ctx context.Context, s *session) ffmpegJob {
	return ffmpegJob{args: s.profile.Args(h.streamDetails(ctx, s)), doing: "converting the sound of", does: "convert the sound of",
		take: func(about []any) bool {
			if h.repairsRunning.Add(1) > maxRepairs {
				h.repairsRunning.Add(-1)
				h.log.Warn("ffmpeg has as many streams as it may; this one's sound plays as its source sends it",
					append(about, "most", maxRepairs)...)
				return false
			}
			return true
		},
		give: func() { h.repairsRunning.Add(-1) },
	}
}

// softwareJob returns the job of transcoding s's stream in software, or
// why there is none, with more about it, for the log.
func (h *Hub) softwareJob(ctx context.Context, s *session, about []any) (ffmpegJob, string, []any) {
	if h.ffmpeg == "" || !h.encoder.Has(s.profile.Encoder()) {
		return ffmpegJob{}, "a stream's output profile transcodes it, but this server's ffmpeg lacks the encoder that it needs; it plays as its source sends it",
			[]any{"needs", s.profile.Encoder()}
	}
	limit := h.transcodeCap(ctx)
	if limit == 0 {
		return ffmpegJob{}, "a stream's output profile transcodes it, but transcoding is off; it plays as its source sends it", nil
	}
	return ffmpegJob{args: s.profile.Args(h.streamDetails(ctx, s)), doing: "transcoding", does: "transcode", how: "in software",
		instead: "it is transcoded in software", about: about[6:], watch: true,
		take: func(about []any) bool {
			if !h.takeEncode(s.deviceID, limit) {
				h.log.Warn("the server transcodes as many streams as it may; this one plays as its source sends it",
					append(about, "most", limit)...)
				return false
			}
			s.encoding.Add(1)
			return true
		},
		give: func() {
			h.endEncode(s.deviceID)
			s.encoding.Add(-1)
		},
	}, "", nil
}

// transcodesLive reports whether the hub transcodes a device's or player's
// stream of an entry now, so that a channel whose source sends HLS gets a
// continuous link, which the relay makes one stream for ffmpeg (D61).
func (h *Hub) transcodesLive(deviceID int64, entry store.PlayableEntry) bool {
	ctx := context.Background()
	p, _ := h.streamProfile(ctx, deviceID, entry)
	if !p.Transcodes() || h.ffmpeg == "" {
		return false
	}
	return (h.encoder.Has(p.Encoder()) && h.transcodeCap(ctx) > 0) || h.gpuTranscodes(ctx, p)
}
