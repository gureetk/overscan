// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"errors"
	"fmt"
	"math"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/playout"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streamprofile"
	"overscan.gureet.ca/internal/tsjoin"
)

// Channels of the household's own (D157, D158, D161). Such a channel plays
// only while someone watches it. Its first screen starts its tuner, a
// shared tuner whatever the shared tuner's switch says (D93), whose input
// is the channel's playout: one ffmpeg at a time makes the programme on
// now, from the place that the clock has reached in its file, and then
// each programme after it, in the channel's one form, and the joiner makes
// of them one MPEG-TS stream whose clock and counters run on, at the pace
// at which it plays. Every screen, box, Stalker client, player and HLS
// player alike, reads the tuner's buffer. The playout takes one of the
// numbers of transcodes at a time for as long as it runs, on the graphics
// or in software, and a channel that finds them full does not start. Each
// programme's file is read as a film's is (D68), by a session of its own
// that counts against its source's limit. A file that cannot be read gives
// the channel's card for its time.

const (
	// ownLead is how far ahead of the clock the playout runs, so that the
	// next programme's ffmpeg can start without the screens waiting.
	ownLead = 3 * time.Second
	// ownShortest is the least of a programme left to play: less goes by
	// without a picture.
	ownShortest = time.Second
	// ownNothing is how long the card plays at a time where nothing is laid
	// out, before the playout looks again.
	ownNothing = 5 * time.Minute
	// ownSpeedEvery is how often the playout notes how fast ffmpeg goes,
	// once it has gone for ownSpeedAfter.
	ownSpeedEvery = 5 * time.Second
	ownSpeedAfter = 10 * time.Second
)

// ownFirstOutput is how long a programme's ffmpeg may take to make its
// first bytes, and ownRetry how long the playout waits before it looks
// again at a schedule that it could not read, or tries again a card that
// it could not make; variables so that tests can shorten them.
var (
	ownFirstOutput = 30 * time.Second
	ownRetry       = 10 * time.Second
)

// OwnSchedule says what the household's own channels play: it is the
// playout's manager (playout.Manager).
type OwnSchedule interface {
	// At returns the programme of an own channel on at t, or false and
	// when the next starts, the zero time if none is laid out.
	At(ctx context.Context, channel int64, t time.Time) (store.OwnProgramme, bool, time.Time, error)
	// Card returns the file of the channel's card in form f.
	Card(ctx context.Context, channel int64, f playout.Form) (string, error)
}

// ownSourceInfo is the built-in source, which the hub knows apart from the
// sources it is given.
type ownSourceInfo struct {
	id   int64
	name string
}

// UseOwnChannels gives the hub the schedules of the household's own
// channels. Without them, such a channel cannot play.
func (h *Hub) UseOwnChannels(s OwnSchedule) { h.ownSchedule = s }

// UseOwnSource tells the hub which source is the built-in source of the
// household's own channels, once it is made.
func (h *Hub) UseOwnSource(id int64, name string) {
	h.ownSource.Store(&ownSourceInfo{id: id, name: name})
}

// ownStream is the playout of a channel of the household's own, on its
// tuner's session.
type ownStream struct {
	id   int64 // the own channel
	form playout.Form
	// device is the stand-in device that the playout's transcode counts
	// for, apart from every device (D155); hw, when not nil, has the
	// graphics make it.
	device int64
	hw     *streamprofile.Hardware

	mu      sync.Mutex
	playing string // what plays now, for the admin
}

// now returns what the playout plays now.
func (o *ownStream) now() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.playing
}

func (o *ownStream) set(what string) {
	o.mu.Lock()
	o.playing = what
	o.mu.Unlock()
}

// errOwnSources is why an account cannot play a channel of the
// household's own: it does not use every source of what the channel plays.
var errOwnSources = errors.New("the account does not use every source that the channel plays from")

// errNoOwn is why a channel of the household's own cannot play: the hub
// has no schedules, or no folder for buffers.
var errNoOwn = errors.New("the server cannot play the household's own channels")

// openOwn returns the session that c starts for a channel of the
// household's own: a screen on its tuner if one runs, or else on a new
// one, which takes one of the numbers of transcodes at a time. It fails
// with ErrBusy when they are full, errOwnSources for an account that may
// not play it, or ErrAccountLimit.
func (h *Hub) openOwn(ctx context.Context, c claims, token string, entry store.PlayableEntry) (*session, error) {
	id, ok := store.OwnChannelID(entry.StreamURL)
	if !ok || h.ownSchedule == nil || h.shiftDir == "" {
		return nil, errNoOwn
	}
	// An account that uses only some sources plays a channel of the
	// household's own only if it uses the sources of what it plays (D161).
	u, err := h.sourcesOf(ctx, c.deviceID)
	if err != nil {
		return nil, err
	}
	sources, err := h.store.OwnSources(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, src := range sources {
		if !u.Uses(src) {
			return nil, errOwnSources
		}
	}
	screen := &session{token: token, channelID: entry.ChannelID, sourceID: entry.SourceID, channel: entry.Name,
		streamURL: entry.StreamURL, canShift: c.shift, cut: c.cut}
	screen.account, screen.accountLimit, _ = h.viewer(ctx, c.deviceID)
	// One request at a time looks for the channel's tuner and starts it.
	// Two that found none at once would each take one of the numbers of
	// transcodes at a time, and the later would be refused where they are
	// short, though it could have shared the earlier's playout.
	h.ownOpens.Lock()
	defer h.ownOpens.Unlock()
	if s, ok, err := h.joinTuner(c, screen); ok || err != nil {
		return s, err
	}
	if h.ownStarts != nil {
		h.ownStarts()
	}

	oc, err := h.store.OwnChannel(ctx, id)
	if err != nil {
		return nil, err
	}
	prof, err := h.store.TranscodeProfile(ctx, oc.Profile)
	if err != nil {
		return nil, fmt.Errorf("the channel's profile %q: %w", oc.Profile, err)
	}
	o := &ownStream{id: id, form: playout.NewForm(prof, oc.Rate), device: hlsFeedDeviceBase - hlsFeedDevices.Add(1)}
	t := &session{channelID: entry.ChannelID, sourceID: entry.SourceID, channel: entry.Name, streamURL: entry.StreamURL,
		shared: true, nonce: mathrand.Uint64(), own: o, profile: o.form.Profile, profileBy: "channel"}
	keep := sharedKeep
	if minutes, err := h.store.Timeshift(ctx); err == nil && minutes > 0 {
		keep = time.Duration(minutes) * time.Minute
	}
	b, err := newShift(filepath.Join(h.shiftDir, strconv.FormatUint(t.nonce, 16)), keep, h.now)
	if err != nil {
		h.log.Warn("cannot make the buffer of a channel of the household's own", "channel", entry.Name, "error", err)
		return nil, errNoOwn
	}
	t.shift = b
	if !h.takeOwnSlot(ctx, t) {
		b.close()
		return nil, ErrBusy
	}
	return h.startTuner(c, screen, t)
}

// ownHardware returns how the graphics make a form's video, and whether
// they do: they make its codec. The pictures are put in the form in
// software and uploaded, since the form sets them in black bars.
func (h *Hub) ownHardware(p streamprofile.Profile) (streamprofile.Hardware, bool) {
	f := h.gpu.Load()
	if f == nil || !f.Usable() {
		return streamprofile.Hardware{}, false
	}
	e := f.Encodes[p.VideoCodec()]
	if !e.OK {
		return streamprofile.Hardware{}, false
	}
	return streamprofile.Hardware{Device: f.Device, LowPower: e.LowPower, ICQ: e.ICQ, VBR: e.VBR}, true
}

// takeOwnSlot takes one of the numbers of transcodes at a time for a
// playout: on the graphics, where they make its codec and have room, else
// in software. It reports false, and logs why, when neither can.
func (h *Hub) takeOwnSlot(ctx context.Context, t *session) bool {
	o := t.own
	p := o.form.Profile
	about := []any{"channel", t.channel, "profile", p.Name}
	gpuMost := 0
	if hw, ok := h.ownHardware(p); ok {
		if gpuMost = h.gpuCap(ctx); gpuMost > 0 && h.takeGPU(o.device, gpuMost) {
			o.hw = &hw
			t.encoding.Add(1)
			t.graphics.Add(1)
			return true
		}
	}
	softMost := 0
	if h.ffmpeg != "" && h.encoder.Has(p.Encoder()) {
		if softMost = h.transcodeCap(ctx); softMost > 0 && h.takeEncode(o.device, softMost) {
			t.encoding.Add(1)
			return true
		}
	}
	if gpuMost == 0 && softMost == 0 {
		h.log.Warn("a channel of the household's own cannot start: this server cannot transcode with its profile now",
			append(about, "needs", p.Encoder())...)
		return false
	}
	h.log.Warn("a channel of the household's own cannot start: the server transcodes as many streams as it may",
		append(about, "most_on_graphics", gpuMost, "most_in_software", softMost)...)
	return false
}

// giveOwnSlot gives a playout's slot back.
func (h *Hub) giveOwnSlot(t *session) {
	o := t.own
	if o.hw != nil {
		h.endGPU(o.device)
		t.graphics.Add(-1)
	} else {
		h.endEncode(o.device)
	}
	t.encoding.Add(-1)
}

// toSoftware moves a playout that the graphics failed onto the processor,
// if one of its numbers at a time is free, and reports whether it did.
func (h *Hub) toSoftware(t *session) bool {
	o := t.own
	if o.hw == nil || h.ffmpeg == "" || !h.encoder.Has(o.form.Profile.Encoder()) {
		return false
	}
	most := h.transcodeCap(t.ctx)
	if most == 0 || !h.takeEncode(o.device, most) {
		return false
	}
	h.endGPU(o.device)
	t.graphics.Add(-1)
	o.hw = nil
	return true
}

// shiftOut counts what the playout writes into its tuner's buffer.
type shiftOut struct {
	b *shift
	s *session
}

func (w shiftOut) Write(p []byte) (int, error) {
	n, err := w.b.Write(p)
	w.s.bytes.Add(int64(n))
	return n, err
}

// playOwn plays a channel of the household's own into its tuner's buffer
// while the tuner lasts: from the programme on now, at the place it has
// reached, then each programme after it, with the card where nothing can
// play, all joined into one stream that keeps to the clock.
func (h *Hub) playOwn(t *session) {
	o := t.own
	b := t.shift
	defer b.close()
	defer h.giveOwnSlot(t)
	how := "software"
	if o.hw != nil {
		how = "graphics"
	}
	h.log.Info("a channel of the household's own plays, made by one transcode that every screen on it shares",
		"channel", t.channel, "form", o.form.Size()+" at "+o.form.Rate, "profile", o.form.Profile.Name, "on", how)
	b.begin()
	b.Header().Set("Content-Type", "video/mp2t")
	b.WriteHeader(http.StatusOK)
	defer b.done()

	start := h.now()
	j := tsjoin.New(t.ctx, shiftOut{b, t}, tsjoin.Options{Start: start, Lead: ownLead, Now: h.now})
	pos := start
	for t.ctx.Err() == nil {
		prog, on, next, err := h.ownSchedule.At(t.ctx, o.id, pos)
		if err != nil {
			if t.ctx.Err() != nil {
				return
			}
			h.log.Warn("cannot read the schedule of a channel of the household's own; its card plays meanwhile",
				"channel", t.channel, "error", err)
			on, next = false, pos.Add(ownRetry)
		}
		var stop time.Time
		why := "its programme ended early"
		if on {
			stop = prog.Stop
			if from := pieceFrom(pos, start, j.Reached()); stop.Sub(from) >= ownShortest {
				h.ownProgramme(t, j, prog, from, start)
			}
		} else {
			stop = next
			if stop.IsZero() || stop.Sub(pos) > ownNothing {
				stop = pos.Add(ownNothing)
			}
			o.set("")
			why = "nothing is laid out for this time"
		}
		// A programme that ended before its time, or failed, and a time
		// with nothing laid out, give the card until stop. A card that
		// fails is tried again until the clock nears stop, so that what
		// follows starts on time: not early, with the screens waiting on
		// it and its source's connection held.
		for tried := false; t.ctx.Err() == nil; tried = true {
			reached := start.Add(j.Reached())
			if stop.Sub(reached) < ownShortest || tried && !h.now().Add(ownLead).Before(stop) {
				break
			}
			h.ownCard(t, j, reached, stop, start, why)
		}
		pos = stop
	}
}

// pieceFrom returns where the piece of a programme that plays from pos
// starts on the stream's timeline, which starts at start: at pos, or where
// the stream has reached, if later. ffmpeg makes a whole number of
// pictures, so each piece can run over its time by up to one; starting
// the next from where the stream has reached, and so making it shorter,
// keeps that from adding up through the joins.
func pieceFrom(pos, start time.Time, reached time.Duration) time.Time {
	if r := start.Add(reached); r.After(pos) {
		return r
	}
	return pos
}

// ownProgramme plays a programme from pos to its end: its file through
// ffmpeg, read by a session of its own that counts against its source's
// limit, with what the file holds measured first if it is not known.
func (h *Hub) ownProgramme(t *session, j *tsjoin.Joiner, prog store.OwnProgramme, pos, start time.Time) {
	o := t.own
	ctx := t.ctx
	about := []any{"channel", t.channel, "title", prog.Name}
	o.set(prog.Name)
	item, err := h.store.OwnPlayable(ctx, prog.TitleID, prog.EpisodeID)
	if err != nil {
		if ctx.Err() == nil {
			h.log.Warn("a programme of a channel of the household's own cannot be found; its card plays for its time",
				append(about, "error", err)...)
		}
		return
	}
	c := h.itemClaims(o.device, item)
	s := itemSession(h.sign(c), item)
	s.ownRead = true
	if _, err := h.admit(c, s); err != nil {
		if !errors.Is(err, errStopping) {
			h.log.Warn("the source of a programme of a channel of the household's own has no free connection; its card plays for its time",
				append(about, "source", h.source(item.SourceID).Name, "error", err)...)
		}
		return
	}
	defer func() {
		h.mu.Lock()
		h.end(s, "its programme ended")
		h.mu.Unlock()
	}()
	stop := context.AfterFunc(ctx, func() {
		h.mu.Lock()
		h.end(s, "the channel stopped")
		h.mu.Unlock()
	})
	defer stop()
	info, err := h.ownMedia(s, item)
	if err != nil {
		if ctx.Err() == nil {
			h.log.Warn("cannot read what a programme's file holds; the card plays for its time", append(about, "error", err)...)
		}
		return
	}
	from := pos.Sub(prog.Start).Seconds()
	length := prog.Stop.Sub(pos).Seconds()
	about = append(about, "from", clockTime(from))
	for tries := 0; tries < 2 && s.ctx.Err() == nil; tries++ {
		fctx, done, err := h.beginTurn(s.ctx, s, nil)
		if errors.Is(err, ErrLimit) {
			// Another stream took the source's connection between two
			// tries.
			h.log.Warn("the source of a programme of a channel of the household's own has no free connection; its card plays for its time",
				append(about, "source", h.source(item.SourceID).Name, "error", err)...)
			return
		}
		if err != nil {
			return
		}
		in, closeIn, err := h.openInput(fctx, s)
		if err != nil {
			done()
			h.log.Error("cannot serve a programme's file to ffmpeg", append(about, "error", err)...)
			return
		}
		args := o.form.Args(playout.Programme{Input: in, From: from, Length: length, Info: info, ToneMap: h.encoder.ToneMap,
			Hardware: o.hw})
		j.Piece(pos.Sub(start))
		h.log.Info("a channel of the household's own plays a programme", about...)
		sent, failed := h.runOwn(fctx, t, j, args, about)
		closeIn()
		done()
		if sent || ctx.Err() != nil {
			return
		}
		if o.hw == nil || !h.toSoftware(t) {
			h.log.Warn("ffmpeg could not make a programme of a channel of the household's own; the card plays for its time",
				append(about, "ffmpeg", failed)...)
			return
		}
		h.log.Warn("ffmpeg could not make a programme on the graphics; the channel is transcoded in software from now on",
			append(about, "ffmpeg", failed)...)
	}
}

// ownMedia returns what a programme's file holds: as the store keeps it,
// or else, and for a file in a folder that has changed, as ffprobe reads
// it now, which the store then keeps (D68).
func (h *Hub) ownMedia(s *session, item store.PlayableItem) (media.Info, error) {
	titleID, episodeID := item.MediaKey()
	info, known, err := h.store.Media(s.ctx, titleID, episodeID)
	if err != nil {
		return media.Info{}, err
	}
	var size, mtime int64
	if item.Folder != "" {
		if size, mtime, err = fileVersion(item); err != nil {
			return media.Info{}, err
		}
		known = known && info.Size == size && info.ModTime == mtime
	}
	if known {
		return info, nil
	}
	if !h.CanConvert() {
		return media.Info{}, errors.New("the server has no ffprobe")
	}
	if info, err = h.probe(s.ctx, s); err != nil {
		return media.Info{}, err
	}
	info.Size, info.ModTime = size, mtime
	if err := h.store.SetMedia(s.ctx, titleID, episodeID, info, h.now()); err != nil {
		h.log.Warn("cannot keep what a title's file holds", "title", item.Name, "error", err)
	}
	return info, nil
}

// ownCard plays the channel's card from from to to, and why says, for the
// log, why it plays.
func (h *Hub) ownCard(t *session, j *tsjoin.Joiner, from, to, start time.Time, why string) {
	o := t.own
	if to.Sub(from) < ownShortest || t.ctx.Err() != nil {
		return
	}
	about := []any{"channel", t.channel, "until", to.Local().Format(time.TimeOnly), "reason", why}
	path, err := h.ownSchedule.Card(t.ctx, o.id, o.form)
	if err != nil {
		if t.ctx.Err() != nil {
			return
		}
		h.log.Error("cannot draw the card of a channel of the household's own", append(about, "error", err)...)
		// Nothing to send: the screens wait, as for a source that pauses.
		_ = sleepContext(t.ctx, min(to.Sub(h.now()), ownRetry))
		return
	}
	h.log.Info("a channel of the household's own shows its card", about...)
	for tries := 0; tries < 2; tries++ {
		j.Piece(from.Sub(start))
		sent, failed := h.runOwn(t.ctx, t, j, o.form.Card(path, to.Sub(from).Seconds(), o.hw), about)
		if sent || t.ctx.Err() != nil {
			return
		}
		if o.hw == nil || !h.toSoftware(t) {
			h.log.Error("ffmpeg could not make the card of a channel of the household's own", append(about, "ffmpeg", failed)...)
			_ = sleepContext(t.ctx, min(to.Sub(h.now()), ownRetry))
			return
		}
	}
}

// runOwn runs ffmpeg with args, one piece of a playout, and joins what it
// makes into the stream. It reports whether the piece placed a picture,
// and, if not, ffmpeg's last words.
func (h *Hub) runOwn(ctx context.Context, t *session, j *tsjoin.Joiner, args []string, about []any) (bool, string) {
	progressIn, progressOut, err := os.Pipe()
	if err != nil {
		h.log.Error("cannot start ffmpeg for a channel of the household's own", append(about, "error", err)...)
		return false, ""
	}
	defer progressIn.Close()
	fctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(fctx, h.ffmpeg, append([]string{"-progress", progressFD}, args...)...)
	cmd.Env = []string{} // nothing from Overscan's environment
	cmd.Dir = "/"
	cmd.WaitDelay = convertDrain
	messages := &messageTail{log: h.log, about: about}
	cmd.Stderr = messages
	cmd.ExtraFiles = []*os.File{progressOut}
	keepChild(cmd)
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	progressOut.Close() // ffmpeg has its own, and the progress ends with it
	if err != nil {
		h.log.Error("cannot start ffmpeg for a channel of the household's own", append(about, "error", err)...)
		return false, ""
	}
	progress := followProgress(progressIn)
	var tooSlow atomic.Bool
	first := time.AfterFunc(ownFirstOutput, func() {
		tooSlow.Store(true)
		stop()
	})
	defer first.Stop()
	buf := make([]byte, copyBufferBytes)
	noted := time.Now()
	for {
		waiting := time.Now()
		n, rerr := stdout.Read(buf)
		progress.read(n, time.Since(waiting))
		if n > 0 {
			first.Stop()
			if _, werr := j.Write(buf[:n]); werr != nil {
				stop()
				break
			}
		}
		if time.Since(noted) >= ownSpeedEvery {
			noted = time.Now()
			if speed, ok := progress.speed(ownSpeedAfter); ok {
				t.speed.Store(math.Float64bits(speed))
				t.behind.Store(speed < 1)
			}
		}
		if rerr != nil {
			break
		}
	}
	werr := cmd.Wait()
	placed := j.End() == nil
	switch {
	case placed || ctx.Err() != nil:
	case tooSlow.Load():
		h.log.Warn("ffmpeg made nothing of a piece of a channel of the household's own in a while, so the hub stopped it",
			append(slices.Clip(about), "waited", ownFirstOutput, "ffmpeg", messages.String())...)
	case werr != nil:
		h.log.Warn("ffmpeg stopped a piece of a channel of the household's own before it made a picture",
			append(slices.Clip(about), "error", werr, "ffmpeg", messages.String())...)
	}
	return placed, messages.String()
}

// Measure measures a film's or an episode's file with ffprobe, for the
// schedule of a channel of the household's own, and keeps what it holds
// (D68). The file is read by a session of its own, which counts against
// its source's limit; with the source full, it fails with ErrLimit.
func (h *Hub) Measure(ctx context.Context, item store.PlayableItem) error {
	if !h.CanConvert() {
		return errors.New("the server has no ffmpeg and ffprobe")
	}
	c := h.itemClaims(hlsFeedDeviceBase-hlsFeedDevices.Add(1), item)
	s := itemSession(h.sign(c), item)
	s.ownRead = true
	if _, err := h.admit(c, s); err != nil {
		return err
	}
	defer func() {
		h.mu.Lock()
		h.end(s, "measured")
		h.mu.Unlock()
	}()
	stop := context.AfterFunc(ctx, func() {
		h.mu.Lock()
		h.end(s, "stopped")
		h.mu.Unlock()
	})
	defer stop()
	_, err := h.ownMedia(s, item)
	return err
}
