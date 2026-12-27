// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/stall"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streaminfo"
	"overscan.gureet.ca/internal/streamprofile"
)

// Watching a channel, a film or an episode in the admin's page (D201), in
// the browser's own player. Nothing here starts by itself: WatchChannel and
// WatchTitle open a stream when the administrator asks for one, and what the
// browser then asks for, ServeWatched serves, but never starts.
//
// A channel is HLS that the hub cuts from the channel's shared tuner, as for
// players (D153), so that watching a channel that already plays takes no
// more of its source. A browser plays H.264 with AAC, so other sound is
// converted, and any other picture is transcoded where the server transcodes
// live channels.
//
// A title whose file the browser plays is that file. Any other goes through
// ffmpeg, as for a box (D68), and is cut into segments as ffmpeg makes them,
// from the time asked for: its length in segments is not known before, so
// the page starts it again to go somewhere else in it.

// WatchOutput is the output, as Player has it, of the browsers that watch in
// the admin's page. They are no account's.
const WatchOutput = "admin"

const (
	// watchKey marks a tuner's feeds for the admin's page (feedKey).
	watchKey = "watch "
	// watchMin is how long a segment for the admin's page lasts at least,
	// and watchTarget its target duration in seconds: shorter than for
	// players, so that a channel starts sooner, whatever the source's
	// keyframes. A segment that finds none in watchTarget ends without.
	watchMin    = time.Second
	watchTarget = 2
	// watchFirst is how many segments the first playlist lists. A browser
	// starts three from the end of a live playlist, and Chromium fails on
	// one that has fewer. They are watchQuick long, so that a channel shows
	// as soon as that much of it has come.
	watchFirst = 3
	watchQuick = 1400 * time.Millisecond
	// watchListed is the fewest segments that later playlists list: as many
	// as may lie between two keyframes, and those that the browser holds.
	watchListed = 15
	// titleMin is how long a segment of a title lasts at least.
	titleMin = 2 * time.Second
	// watchDetails is how long after a channel's first bytes the hub waits
	// to read what it holds.
	watchDetails = 4 * time.Second
	// watchTick is how often the hub looks while it waits.
	watchTick = 50 * time.Millisecond

	// A title that goes through ffmpeg is made up to titleAhead further than
	// what the browser has asked for. Its playlist lists watchFirst segments
	// past that, so that a player that starts near the playlist's end starts
	// at the title's, and titleBehind before it; its buffer keeps titleKeep.
	titleAhead  = time.Minute
	titleBehind = 15
	titleKeep   = 5 * time.Minute
)

// watchRefused is how long a source may go on refusing a channel before the
// hub gives up on it: a source may refuse the first request while it still
// counts a stream that has just ended. A variable so that tests can shorten
// it.
var watchRefused = 5 * time.Second

var (
	watchPace = feedPace{min: watchMin, first: watchFirst, window: watchListed, kept: 2 * watchListed, target: watchTarget, quick: watchQuick}
	// A film's keyframes can be far apart anywhere in it, so its target
	// duration is the longest from the start.
	titlePace = feedPace{min: titleMin, first: watchFirst, window: hlsWindow, kept: 10 * hlsKept, target: int(hlsMaxTarget / time.Second)}
)

// Why the hub cannot play something in the admin's page.
var (
	// ErrCannotWatch says that the hub has no folder for buffers, or that
	// the channel is a radio station.
	ErrCannotWatch = errors.New("hub: it cannot play in a browser")
	// ErrNoHLS says that the browser gets it as HLS alone, which it does
	// not play by itself.
	ErrNoHLS = errors.New("hub: the browser does not play HLS")
	// ErrSilent says that the source sent nothing that can be played, in the
	// time that the hub waits.
	ErrSilent = errors.New("hub: the source sent nothing to play")
)

// AnswerError says that a source answered a request for a stream with an
// error, or, with a Status of 0, that it could not be reached.
type AnswerError struct{ Status int }

func (e *AnswerError) Error() string {
	if e.Status == 0 {
		return "hub: the source cannot be reached"
	}
	return fmt.Sprintf("hub: the source answered %d %s", e.Status, http.StatusText(e.Status))
}

// CanPlay is what a browser says that it plays by itself.
type CanPlay struct{ HLS, Matroska bool }

// Watched is what plays in the admin's page.
type Watched struct {
	// Key names it for ServeWatched and StopWatching, and File is what the
	// browser asks for first.
	Key, File string
	// List says that File is a playlist, in which a title starts at From: to
	// go elsewhere in the title, it is asked for again. In a title's own
	// file, the browser goes to From itself.
	List bool
	// SourceID is the source that it comes from, which for a channel may be
	// one of its backups'; Shared says that the source sent the channel to
	// someone already, so that this takes no more of it.
	SourceID int64
	Shared   bool
	// Holds says what the source sends, such as "1080i H.264, AC-3"; ""
	// if not known. Sound and Picture say that the hub converts them.
	Holds          string
	Sound, Picture bool
	// Unplayed is the picture's codec, and Unheard the sound's, where not
	// every browser plays it and the hub does not convert it, such as
	// "HEVC" and "AC-3"; "" otherwise.
	Unplayed, Unheard string
	// From is where a title starts, and Duration how long it lasts, in
	// seconds, 0 if not known.
	From, Duration float64
}

// Viewer returns the device ID under which a browser at an address, with a
// user agent, watches in the admin's page.
func (h *Hub) Viewer(address, agent string) int64 { return h.Player(0, WatchOutput, address, agent) }

// WatchChannel starts a lineup's entry for a viewer and returns it once a
// browser can play it: the entry's stream, or the first of its backups'
// that starts (D109).
func (h *Hub) WatchChannel(ctx context.Context, viewer int64, entry store.PlayableEntry) (Watched, error) {
	if h.shiftDir == "" || entry.Radio {
		return Watched{}, ErrCannotWatch
	}
	var first error
	for _, try := range h.candidates(entry) {
		w, err := h.watchChannel(ctx, viewer, try)
		if err == nil {
			return w, nil
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil || errors.Is(err, errStopping) {
			break
		}
		h.log.Warn("a channel does not start in the admin's page", "channel", entry.Name,
			"source", h.source(try.SourceID).Name, "device", viewer, "reason", err.Error())
	}
	return Watched{}, first
}

// watchChannel starts one of a channel's streams for a viewer.
func (h *Hub) watchChannel(ctx context.Context, viewer int64, entry store.PlayableEntry) (Watched, error) {
	c := claims{kind: kindEntry, entryID: entry.EntryID, deviceID: viewer, expires: h.now().Add(linkTTL).Unix(),
		nonce: mathrand.Uint64(), cut: true}
	key := h.sign(c)
	s, err := h.openShared(ctx, c, key, entry)
	if errors.Is(err, errNotShared) || errors.Is(err, errNoOwn) {
		return Watched{}, ErrCannotWatch
	}
	if err != nil {
		return Watched{}, err
	}
	drop := func(err error) (Watched, error) {
		h.StopWatching(key)
		return Watched{}, err
	}
	if err := h.begin(s); err != nil {
		return drop(err)
	}
	defer h.finish(s)
	details, err := h.awaitDetails(ctx, s.tuner)
	if err != nil {
		return drop(err)
	}
	profile, unplayed := watchProfile(details, entry.Transcode.Never)
	h.mu.Lock()
	s.watched, s.profile, s.profileBy = true, profile, "the admin's page"
	shared := len(s.tuner.screens) > 1
	h.mu.Unlock()
	f := h.cutFeed(ctx, s)
	if f == nil {
		return drop(ErrSilent)
	}
	ready, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(s.ctx, stop)()
	if ok, _ := f.ready(ready); !ok {
		if ctx.Err() != nil {
			return drop(ctx.Err())
		}
		return drop(ErrSilent)
	}
	w := Watched{Key: key, File: mediaName, List: true, SourceID: entry.SourceID, Shared: shared, Holds: details.Summary(),
		Unplayed: unplayed}
	switch {
	case f.x != nil:
		w.Sound, w.Picture = true, !f.x.profile.KeepVideo
	case profile.Transcodes():
		// The hub cannot convert it now, so it goes as it comes.
		if !profile.KeepVideo {
			w.Unplayed = details.Video
		}
		if len(details.Audio) > 0 && details.Audio[0] != "AAC" {
			w.Unheard = details.Audio[0]
		}
	}
	h.log.Info("a channel plays in the admin's page", "channel", entry.Name, "source", h.source(entry.SourceID).Name, "device", viewer,
		"holds", w.Holds, "sound_converted", w.Sound, "picture_converted", w.Picture)
	return w, nil
}

// watchProfile returns the profile through which a browser gets a channel
// that holds d, and the picture's codec where not every browser plays it and
// it is set never to be transcoded. A picture that has not been read is
// taken to be H.264, as nearly every channel's is.
func watchProfile(d streaminfo.Details, never bool) (streamprofile.Profile, string) {
	plays := d.Video == "" || d.Video == "H.264" && d.BitDepth <= 8
	switch {
	case !plays && !never:
		return streamprofile.Browser, ""
	case len(d.Audio) == 0 && d.Video != "" || len(d.Audio) > 0 && d.Audio[0] == "AAC":
		// The sound is AAC already, or there is none.
		if plays {
			return streamprofile.Profile{}, ""
		}
		return streamprofile.Profile{}, d.Video
	case !plays:
		return streamprofile.BrowserSound, d.Video
	}
	return streamprofile.BrowserSound, ""
}

// awaitDetails waits until a shared tuner's source sends its channel, and
// returns what it holds once the hub has read it, or, watchDetails later,
// what it held before. It fails if the source refuses it for longer than
// watchRefused, or sends nothing.
func (h *Hub) awaitDetails(ctx context.Context, t *session) (streaminfo.Details, error) {
	if t.own != nil {
		// A channel of the household's own is made in one form (D158).
		d := streaminfo.Details{Video: "H.264", Height: t.own.form.Height, Audio: []string{"AAC"}}
		if t.own.form.Profile.Codec == streamprofile.HEVC {
			d.Video = "HEVC"
		}
		if t.own.form.Profile.Sound == streamprofile.SoundAC3 {
			d.Audio = []string{"AC-3"}
		}
		return d, nil
	}
	tick := time.NewTicker(watchTick)
	defer tick.Stop()
	begun := time.Now()
	var came, refused time.Time
	for {
		if d := t.details.Load(); d != nil {
			return *d, nil
		}
		now := time.Now()
		switch status := t.shift.answer(); {
		case t.shift.written() > 0:
			if came.IsZero() {
				came = now
			}
			if now.Sub(came) >= watchDetails {
				return h.streamDetails(ctx, t), nil
			}
		case status != 0 && status != http.StatusOK:
			if refused.IsZero() {
				refused = now
			}
			if now.Sub(refused) >= watchRefused {
				return streaminfo.Details{}, &AnswerError{Status: int(t.refusal.Load())}
			}
		case now.Sub(begun) >= hlsFirstWait:
			return streaminfo.Details{}, ErrSilent
		}
		select {
		case <-ctx.Done():
			return streaminfo.Details{}, ctx.Err()
		case <-t.ctx.Done():
			return streaminfo.Details{}, errEnded
		case <-tick.C:
		}
	}
}

// WatchTitle starts a film or an episode for a viewer, from a time in
// seconds, and returns it once the browser, which says what it can play, can
// play it. A title that plays as its file starts where the browser says.
func (h *Hub) WatchTitle(ctx context.Context, viewer int64, item store.PlayableItem, from float64, can CanPlay) (Watched, error) {
	if err := h.Room(ctx, item.SourceID, viewer); err != nil {
		return Watched{}, err
	}
	pb, err := h.Prepare(ctx, viewer, item, media.Browser(can.Matroska), nil)
	if err != nil {
		return Watched{}, err
	}
	key, _, _ := strings.Cut(strings.TrimPrefix(pb.Path, "/vod/"), ".")
	c, _ := h.verify(key)
	s := h.lookup(c.nonce)
	if s == nil {
		if s, err = h.openItem(ctx, c, key, item); err != nil {
			return Watched{}, err
		}
	}
	h.mu.Lock()
	s.watched = true
	h.mu.Unlock()
	w := Watched{Key: key, File: "film." + item.Container, SourceID: item.SourceID, From: max(from, 0), Duration: pb.Duration}
	info := s.info.Load()
	if info == nil {
		if known, ok, err := h.store.Media(ctx, s.mediaKey[0], s.mediaKey[1]); err == nil && ok {
			info = &known
		}
	}
	if info != nil {
		w.Holds = info.Summary()
	}
	if !pb.Converted {
		if info != nil {
			if v := info.First(media.Video); v != nil && !media.Browser(true).PlaysVideo(*v) {
				w.Unplayed = v.Describe()
			}
		}
		return w, nil
	}
	drop := func(err error) (Watched, error) {
		h.StopWatching(key)
		return Watched{}, err
	}
	if !can.HLS {
		return drop(ErrNoHLS)
	}
	if h.shiftDir == "" {
		return drop(ErrCannotWatch)
	}
	plan := s.plan.Load()
	w.File, w.List = mediaName, true
	w.Sound = slices.ContainsFunc(plan.Tracks, func(t media.Track) bool { return t.Convert })
	w.Picture = plan.Encode || plan.Transcode
	f, err := h.startTitle(s, w.From)
	if err != nil {
		h.log.Warn("cannot make a buffer for a title in the admin's page", "title", item.Name, "error", err)
		return drop(ErrCannotWatch)
	}
	ready, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(s.ctx, stop)()
	if ok, _ := f.ready(ready); !ok {
		switch {
		case ctx.Err() != nil:
			return drop(ctx.Err())
		case f.failed() == http.StatusServiceUnavailable:
			return drop(ErrBusy)
		}
		return drop(ErrSilent)
	}
	return w, nil
}

// StopWatching ends what a viewer plays in the admin's page, which key
// names, and reports whether it played.
func (h *Hub) StopWatching(key string) bool {
	c, ok := h.watchClaims(key)
	if !ok {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[c.nonce]
	if s == nil || s.ended || s.shared {
		return false
	}
	h.endScreen(s, "the admin's page stopped it")
	return true
}

// watchClaims returns the claims of a key that WatchChannel or WatchTitle
// gave.
func (h *Hub) watchClaims(key string) (claims, bool) {
	c, ok := h.verify(key)
	if !ok || !IsPlayer(c.deviceID) {
		return claims{}, false
	}
	p, known := h.PlayerOf(c.deviceID)
	return c, known && p.Output == WatchOutput
}

// ServeWatched serves what a browser asks for of what plays in the admin's
// page, which key names: name is Watched.File, or a segment that its
// playlist lists. The caller has checked that an administrator asks. It
// starts nothing: what has ended is not found.
func (h *Hub) ServeWatched(w http.ResponseWriter, r *http.Request, key, name string) {
	sw := stall.New(w, playerStall)
	defer sw.Done()
	sw.Header().Set("Cache-Control", "no-store")
	guard(sw.Header())
	c, ok := h.watchClaims(key)
	s := h.lookup(c.nonce)
	if !ok || s == nil {
		http.Error(sw, "this stream has ended", http.StatusNotFound)
		return
	}
	h.mu.Lock()
	f, title := s.cutTo, s.title
	h.mu.Unlock()
	switch {
	case title != nil:
		h.serveTitlePart(sw, r, s, title, name)
	case s.cut && f != nil:
		h.servePart(sw, r, s, f, name)
	case s.cut || strings.HasSuffix(name, ".m3u8"):
		http.Error(sw, "this stream has ended", http.StatusNotFound)
	default:
		h.serveFile(sw, r, s)
	}
}

// titleFeed is a film or an episode as ffmpeg makes it for a browser, cut
// into segments as it comes. It is made as the browser asks for it, not at
// the pace of a clock.
type titleFeed struct {
	*hlsFeed
	wake chan struct{} // a request came, or the title's session ended
	off  int64         // where its next bytes go; the maker's alone

	// Guarded by hlsFeed.mu: the latest segment that the browser asked for,
	// -1 for none, when it last asked for anything, whether ffmpeg has made
	// all of the title, and what the hub answered in its place, 0 for
	// nothing.
	asked   int64
	askedAt time.Time
	whole   bool
	answer  int
}

// startTitle has s's title made from the time from, in seconds, and returns
// the feed that it goes into.
func (h *Hub) startTitle(s *session, from float64) (*titleFeed, error) {
	b, err := newShift(filepath.Join(h.shiftDir, strconv.FormatUint(mathrand.Uint64(), 16)), titleKeep, h.now)
	if err != nil {
		return nil, err
	}
	f := &titleFeed{hlsFeed: newFeed("", nil, b, titlePace), wake: make(chan struct{}, 1), asked: -1, askedAt: h.now()}
	h.mu.Lock()
	s.title = f
	h.mu.Unlock()
	if !h.tuners.Go(func() { h.makeTitle(s, f, from) }) {
		b.close()
		f.end()
	}
	return f, nil
}

// makeTitle runs ffmpeg for a title's feed from the time from, and then
// keeps what it made for as long as the browser asks for it. The session
// ends with it.
func (h *Hub) makeTitle(s *session, f *titleFeed, from float64) {
	defer f.b.close()
	defer f.end()
	r := (&http.Request{Method: http.MethodGet, Header: http.Header{},
		URL: &url.URL{Path: "/", RawQuery: "t=" + media.Seconds(from)}}).WithContext(s.ctx)
	h.serveConverted(&titleWriter{h: h, s: s, f: f, header: http.Header{}}, r, s)
	f.made()
	for s.ctx.Err() == nil && !f.left(h.now()) {
		f.await(s.ctx)
	}
	h.mu.Lock()
	h.end(s, "the admin's page stopped asking for it")
	h.mu.Unlock()
}

// made says that ffmpeg has stopped: what it made is the whole title from
// where it started, unless it made nothing.
func (f *titleFeed) made() {
	f.cutter.Flush()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.segs) == 0 {
		f.ended = true
	} else {
		f.whole = true
		if f.target == 0 {
			f.setTarget()
		}
	}
	f.cond.Broadcast()
}

// failed returns the status that the hub answered in place of the title, 0
// for none.
func (f *titleFeed) failed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.answer
}

// left reports whether the browser has stopped asking for the title, as one
// that was closed or has long been paused.
func (f *titleFeed) left(now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return now.Sub(f.askedAt) >= idleTimeout
}

// ahead returns how much of the title is made past what the browser has
// asked for.
func (f *titleFeed) ahead() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	var d time.Duration
	for i := len(f.segs) - 1; i >= 0 && f.segs[i].seq > f.asked; i-- {
		d += f.segs[i].Duration
	}
	return d
}

// await waits for a request of the browser, for a second at most.
func (f *titleFeed) await(ctx context.Context) {
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-f.wake:
	case <-t.C:
	}
}

// ask notes that the browser asked for a segment, or, with -1, for the
// playlist.
func (f *titleFeed) ask(seq int64, now time.Time) {
	f.mu.Lock()
	f.asked, f.askedAt = max(f.asked, seq), now
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// playlist returns the title's playlist: watchFirst segments past the latest
// that the browser asked for, and titleBehind before it, of those that the
// buffer keeps, ending the title where ffmpeg has made it all.
func (f *titleFeed) playlist() string {
	from := f.b.firstKept()
	f.mu.Lock()
	defer f.mu.Unlock()
	var segs []hlsSegment
	for _, s := range f.segs {
		if s.Off >= from && s.seq >= f.asked-titleBehind && s.seq <= f.asked+watchFirst {
			segs = append(segs, s)
		}
	}
	text := f.playlistOf(segs)
	if f.whole && f.asked+watchFirst >= f.next-1 {
		text += "#EXT-X-ENDLIST\n"
	}
	return text
}

// serveTitlePart serves the playlist of a title that ffmpeg makes, or one of
// its segments.
func (h *Hub) serveTitlePart(w http.ResponseWriter, r *http.Request, s *session, f *titleFeed, name string) {
	defer freeAtEnd(s, w)()
	if name == mediaName {
		f.ask(-1, h.now())
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte(f.playlist()))
		return
	}
	seq, ok := segmentNumber(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f.ask(seq, h.now())
	h.serveSegment(w, r, s, f.hlsFeed, seq)
}

// errLeft is why ffmpeg stops making a title: nobody has asked for more of
// it in a while.
var errLeft = errors.New("hub: the browser stopped asking for the title")

// titleWriter is the player that a title's ffmpeg sends to: it puts the
// stream into the feed's buffer and cuts it, and waits while enough is made.
type titleWriter struct {
	h      *Hub
	s      *session
	f      *titleFeed
	header http.Header
	status int
}

func (t *titleWriter) Header() http.Header { return t.header }

func (t *titleWriter) WriteHeader(status int) {
	if t.status != 0 {
		return
	}
	t.status = status
	if status != http.StatusOK {
		t.f.mu.Lock()
		t.f.answer = status
		t.f.mu.Unlock()
	}
}

func (t *titleWriter) Write(p []byte) (int, error) {
	t.WriteHeader(http.StatusOK)
	if t.status != http.StatusOK {
		return len(p), nil // the text of an error
	}
	n, err := t.f.b.Write(p)
	t.f.cutter.Write(t.f.off, p[:n])
	t.f.off += int64(n)
	if err != nil {
		return n, err
	}
	for t.f.ahead() > titleAhead {
		if t.f.left(t.h.now()) {
			return n, errLeft
		}
		t.f.await(t.s.ctx)
		if err := t.s.ctx.Err(); err != nil {
			return n, err
		}
	}
	return n, nil
}
