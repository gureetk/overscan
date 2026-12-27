// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hlscut"
	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streaminfo"
	"overscan.gureet.ca/internal/streamprofile"
)

// clipIn makes 20 seconds of a test picture as MPEG-TS, with a keyframe
// every second and the given encoders of its picture and its sound.
func clipIn(t *testing.T, ffmpeg, video, sound string) []byte {
	t.Helper()
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25:duration=20",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=20",
		"-c:v", video, "-g", "25", "-b:v", "300k", "-c:a", sound, "-ac", "2", "-f", "mpegts", "pipe:1")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Skipf("ffmpeg cannot make a clip in %s and %s: %v: %s", video, sound, err, stderr.String())
	}
	return out.Bytes()
}

// watched asks the hub for a part of what plays in the admin's page.
func (h *harness) watched(key, name, ranged string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/admin/watch/"+name, nil)
	if ranged != "" {
		r.Header.Set("Range", ranged)
	}
	rec := httptest.NewRecorder()
	h.hub.ServeWatched(rec, r, key, name)
	return rec
}

// holds returns what a segment holds.
func holds(t *testing.T, segment []byte) string {
	t.Helper()
	d := streaminfo.New()
	d.Write(segment)
	details, ok := d.Details()
	if !ok {
		t.Fatalf("a segment of %d bytes holds nothing", len(segment))
	}
	return details.Summary()
}

// A channel that the administrator watches in the admin's page plays as HLS
// from the channel's one stream, as its source sends it where a browser
// plays that, and ends when the page stops it.
func TestWatchChannel(t *testing.T) {
	ffmpeg := realFFmpeg(t)
	h, u := cutHarness(t, 1, clipIn(t, ffmpeg, "libx264", "aac"))
	h.hub.UseFFmpeg(ffmpeg, RepairSet)
	ctx := context.Background()
	viewer := h.hub.Viewer("192.0.2.10", "Mozilla/5.0")

	w, err := h.hub.WatchChannel(ctx, viewer, h.entries["clip"])
	if err != nil {
		t.Fatalf("%v; the log:\n%s", err, h.logs.String())
	}
	if !w.List || w.File != mediaName || w.SourceID != h.entries["clip"].SourceID || w.Shared || w.Holds != "180p H.264, AAC" || w.Sound || w.Picture || w.Unplayed != "" {
		t.Errorf("plays %+v", w)
	}
	rec := h.watched(w.Key, w.File, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Fatalf("the playlist: %d %v", rec.Code, rec.Header())
	}
	p := readMedia(t, rec.Body.String())
	if len(p.names) < watchFirst || p.target != 2 {
		t.Fatalf("the playlist %+v", p)
	}
	if rec = h.watched(w.Key, p.names[0], ""); rec.Code != http.StatusOK || holds(t, rec.Body.Bytes()) != "180p H.264, AAC" {
		t.Errorf("a segment: %d", rec.Code)
	}
	for _, name := range []string{"9999.ts", "../x", "film.mp4", "-1.ts"} {
		if rec := h.watched(w.Key, name, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	s := h.hub.Streams()
	if len(s) != 1 || s[0].AccountID != 0 || s[0].Player != "The admin's page at 192.0.2.10" || !s[0].Playing {
		t.Errorf("streams %+v", s)
	}

	// The next channel takes the place of the one before, from the same
	// browser, and another device's never.
	other, err := h.hub.WatchChannel(ctx, viewer, h.entries["other"])
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.watched(w.Key, w.File, ""); rec.Code != http.StatusNotFound {
		t.Errorf("the channel before: %d", rec.Code)
	}
	if _, err := h.hub.WatchChannel(ctx, h.hub.Viewer("192.0.2.11", "Mozilla/5.0"), h.entries["clip"]); !errors.Is(err, ErrLimit) {
		t.Errorf("a second browser at the source's limit: %v", err)
	}

	if !h.hub.StopWatching(other.Key) || h.hub.StopWatching(other.Key) {
		t.Error("the page cannot stop it, or can twice")
	}
	waitFor(t, "the source's connection to close", func() bool { _, open := u.counts(); return open == 0 })
	if rec := h.watched(other.Key, other.File, ""); rec.Code != http.StatusNotFound {
		t.Errorf("what was stopped: %d", rec.Code)
	}
	if got := h.hub.Streams(); len(got) != 0 {
		t.Errorf("streams %+v", got)
	}
}

// Sound that a browser does not play is made AAC, with the picture as it
// is; a picture that it does not play is transcoded, unless the channel is
// set never to be, or the server does not transcode.
func TestWatchChannelConverts(t *testing.T) {
	ffmpeg := realFFmpeg(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name, video, sound string
		transcodes         int
		never              bool
		want               Watched
		segment            string
	}{
		{"Dolby Digital", "libx264", "ac3", 0, false, Watched{Holds: "180p H.264, AC-3", Sound: true}, "180p H.264, AAC"},
		{"MPEG-2", "mpeg2video", "mp2", 1, false, Watched{Holds: "180p MPEG-2 video, MPEG audio", Sound: true, Picture: true}, "180p H.264, AAC"},
		{"MPEG-2, not transcoded", "mpeg2video", "aac", 0, false, Watched{Holds: "180p MPEG-2 video, AAC", Unplayed: "MPEG-2 video"}, "180p MPEG-2 video, AAC"},
		{"MPEG-2 with AC-3, not transcoded", "mpeg2video", "ac3", 0, false, Watched{Holds: "180p MPEG-2 video, AC-3", Unplayed: "MPEG-2 video", Unheard: "AC-3"}, "180p MPEG-2 video, AC-3"},
		{"MPEG-2, never transcoded", "mpeg2video", "ac3", 1, true, Watched{Holds: "180p MPEG-2 video, AC-3", Sound: true, Unplayed: "MPEG-2 video"}, "180p MPEG-2 video, AAC"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, _ := cutHarness(t, 0, clipIn(t, ffmpeg, tt.video, tt.sound))
			h.hub.UseFFmpeg(ffmpeg, RepairSet)
			h.hub.UseEncoder(Encoder{H264: true})
			if err := h.hub.store.SetTranscodes(ctx, tt.transcodes); err != nil {
				t.Fatal(err)
			}
			entry := h.entries["clip"]
			entry.Transcode.Never = tt.never
			w, err := h.hub.WatchChannel(ctx, h.hub.Viewer("192.0.2.10", "Mozilla/5.0"), entry)
			if err != nil {
				t.Fatalf("%v; the log:\n%s", err, h.logs.String())
			}
			if w.Holds != tt.want.Holds || w.Sound != tt.want.Sound || w.Picture != tt.want.Picture || w.Unplayed != tt.want.Unplayed || w.Unheard != tt.want.Unheard {
				t.Errorf("plays %+v, want %+v", w, tt.want)
			}
			p := readMedia(t, h.watched(w.Key, w.File, "").Body.String())
			if len(p.names) < watchFirst {
				t.Fatalf("the playlist %+v", p)
			}
			if got := holds(t, h.watched(w.Key, p.names[1], "").Body.Bytes()); got != tt.segment {
				t.Errorf("a segment holds %s, want %s", got, tt.segment)
			}
			if !h.hub.StopWatching(w.Key) {
				t.Error("it does not stop")
			}
			waitFor(t, "ffmpeg's places to be given back", func() bool { return h.hub.repairsRunning.Load() == 0 })
		})
	}
}

// A source that sends HLS plays too, from the one stream that the hub makes
// of it.
func TestWatchChannelFromHLS(t *testing.T) {
	ffmpeg := realFFmpeg(t)
	clip := clipIn(t, ffmpeg, "libx264", "aac")
	f := newFakeHLS(t, nil)
	f.custom = map[string]http.HandlerFunc{}
	n := 0
	c := hlscut.New(2*time.Second, 4*time.Second, func(s hlscut.Segment) {
		f.custom["/seg/"+strconv.Itoa(n)+".ts"] = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(append(slices.Clone(s.Tables), clip[s.Off:s.Off+s.Len]...))
		}
		n++
	})
	c.Write(0, clip)
	if n < 6 {
		t.Fatalf("%d segments", n)
	}
	f.playlists = map[string]func(int) string{"/channel": func(load int) string {
		last := int64(min(5+load, n-1))
		return livePlaylist(last-5, segs("seg", "", last-5, last))
	}}
	h := newHarnessWith(t, 1, f.srv.URL, []string{"/channel"})
	if err := h.hub.UseTimeshift(filepath.Join(t.TempDir(), "timeshift")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.hub.tuners.Wait)
	w, err := h.hub.WatchChannel(context.Background(), h.hub.Viewer("192.0.2.10", "Mozilla/5.0"), h.entries["channel"])
	if err != nil {
		t.Fatalf("%v; the log:\n%s", err, h.logs.String())
	}
	p := readMedia(t, h.watched(w.Key, w.File, "").Body.String())
	if w.Holds != "180p H.264, AAC" || len(p.names) != watchFirst {
		t.Fatalf("plays %+v with the playlist %+v", w, p)
	}
	if got := holds(t, h.watched(w.Key, p.names[0], "").Body.Bytes()); got != "180p H.264, AAC" {
		t.Errorf("a segment holds %s", got)
	}
	if !h.hub.StopWatching(w.Key) {
		t.Error("it does not stop")
	}
}

// A browser starts three segments from a live playlist's end, and only at a
// keyframe, which a source may send seldom: the first playlist ends where
// that works, and the next list all that came since.
func TestWatchStartsAtAKeyframe(t *testing.T) {
	b, _ := newTestShift(t, time.Minute)
	if _, err := b.Write(make([]byte, 40)); err != nil {
		t.Fatal(err)
	}
	f := newFeed("", nil, b, watchPace)
	for i := range 40 {
		// A keyframe in every fifth, from the first.
		f.add(hlscut.Segment{Off: int64(i), Len: 1, Duration: 2 * time.Second, Key: i%5 == 0})
	}
	if p := readMedia(t, f.firstPlaylist()); p.seq != 35 || len(p.names) != watchFirst || p.target != watchTarget {
		t.Errorf("the first playlist %+v", p)
	}
	if p := readMedia(t, f.mediaPlaylist()); p.seq != 25 || len(p.names) != watchListed {
		t.Errorf("the next %+v", p)
	}
	if n := len(f.segs); n != watchPace.kept {
		t.Errorf("the feed remembers %d segments", n)
	}
}

// Where a source sends a keyframe seldom, a channel plays as soon as
// watchFirst short segments of it have come, and not after as many
// keyframes.
func TestWatchStartsSoon(t *testing.T) {
	f := newFeed("", nil, nil, watchPace)
	ffmpeg := realFFmpeg(t)
	clip := liveClip(t, ffmpeg, 30, 250)
	f.cutter.Write(0, clip)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.segs) < 10 || !f.segs[0].Key || f.segs[1].Key || f.segs[2].Key {
		t.Fatalf("%d segments", len(f.segs))
	}
	for i, s := range f.segs {
		longest := watchTarget*time.Second + hlsOver + 100*time.Millisecond
		if i < watchFirst {
			longest = watchQuick + 100*time.Millisecond
		}
		if s.Duration > longest || s.Duration < watchMin {
			t.Errorf("segment %d lasts %v", i, s.Duration)
		}
	}
}

func TestWatchProfile(t *testing.T) {
	sound, all, none := streamprofile.BrowserSound.Name, streamprofile.Browser.Name, ""
	for _, tt := range []struct {
		d        streaminfo.Details
		never    bool
		profile  string
		unplayed string
	}{
		{streaminfo.Details{Video: "H.264", Audio: []string{"AAC", "AC-3"}}, false, none, ""},
		{streaminfo.Details{Video: "H.264", Audio: []string{"AAC"}}, true, none, ""},
		{streaminfo.Details{Video: "H.264"}, false, none, ""},
		{streaminfo.Details{Video: "H.264", Audio: []string{"AC-3", "AAC"}}, false, sound, ""},
		{streaminfo.Details{Video: "H.264", Audio: []string{"MPEG audio"}}, true, sound, ""},
		{streaminfo.Details{Video: "H.264", BitDepth: 10, Audio: []string{"AAC"}}, false, all, ""},
		{streaminfo.Details{Video: "HEVC", Audio: []string{"AAC"}}, false, all, ""},
		{streaminfo.Details{Video: "HEVC", Audio: []string{"AAC"}}, true, none, "HEVC"},
		{streaminfo.Details{Video: "HEVC", Audio: []string{"AC-3"}}, true, sound, "HEVC"},
		{streaminfo.Details{}, false, sound, ""},
	} {
		if p, unplayed := watchProfile(tt.d, tt.never); p.Name != tt.profile || unplayed != tt.unplayed {
			t.Errorf("%+v, never %v: %q and %q, want %q and %q", tt.d, tt.never, p.Name, unplayed, tt.profile, tt.unplayed)
		}
	}
}

// A channel that does not start says why, and one with a backup plays that.
func TestWatchChannelThatDoesNotStart(t *testing.T) {
	was, wait := watchRefused, hlsFirstWait
	watchRefused, hlsFirstWait = 50*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { watchRefused, hlsFirstWait = was, wait })
	ffmpeg := realFFmpeg(t)
	clip := clipIn(t, ffmpeg, "libx264", "aac")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/refused":
			http.Error(w, "no", http.StatusForbidden)
			return
		case "/broken":
			if c, _, err := http.NewResponseController(w).Hijack(); err == nil {
				c.Close()
			}
			return
		case "/plays":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(clip)
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	h := newHarnessWith(t, 0, srv.URL, []string{"/refused", "/broken", "/silent", "/plays"})
	t.Cleanup(srv.Close)
	ctx := context.Background()
	viewer := h.hub.Viewer("192.0.2.10", "Mozilla/5.0")
	if _, err := h.hub.WatchChannel(ctx, viewer, h.entries["plays"]); !errors.Is(err, ErrCannotWatch) {
		t.Errorf("without a folder for buffers: %v", err)
	}
	if err := h.hub.UseTimeshift(filepath.Join(t.TempDir(), "timeshift")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.hub.mu.Lock()
		for _, s := range h.hub.sessions {
			h.hub.end(s, "the test ended")
		}
		h.hub.mu.Unlock()
		h.hub.tuners.Wait()
	})

	var answer *AnswerError
	if _, err := h.hub.WatchChannel(ctx, viewer, h.entries["refused"]); !errors.As(err, &answer) || answer.Status != http.StatusForbidden {
		t.Errorf("refused: %v", err)
	}
	if _, err := h.hub.WatchChannel(ctx, viewer, h.entries["broken"]); !errors.As(err, &answer) || answer.Status != 0 {
		t.Errorf("a source that breaks off: %v", err)
	}
	if _, err := h.hub.WatchChannel(ctx, viewer, h.entries["silent"]); !errors.Is(err, ErrSilent) {
		t.Errorf("silent: %v", err)
	}
	if n := len(h.hub.Streams()); n != 0 {
		t.Errorf("%d streams go on", n)
	}
	entry := h.entries["refused"]
	entry.Backups = []store.PlayableEntry{h.entries["plays"]}
	hlsFirstWait = wait
	if w, err := h.hub.WatchChannel(ctx, viewer, entry); err != nil || w.Holds != "180p H.264, AAC" {
		t.Errorf("with a backup: %+v, %v", w, err)
	}
	radio := h.entries["plays"]
	radio.Radio = true
	if _, err := h.hub.WatchChannel(ctx, viewer, radio); !errors.Is(err, ErrCannotWatch) {
		t.Errorf("a radio station: %v", err)
	}
}

// What plays for a device or a player is not the admin's page's to serve or
// to stop.
func TestWatchKeys(t *testing.T) {
	h := newItemHarness(t, 0)
	player := h.hub.Player(store.HouseholdAccount, "xtream", "192.0.2.10", "Mozilla/5.0")
	for _, device := range []int64{1, player} {
		link := h.itemLink(device, h.film)
		ask(t, http.MethodGet, link, "bytes=0-9").Body.Close()
		key := strings.TrimSuffix(link[strings.LastIndex(link, "/")+1:], ".mkv")
		if rec := h.watched(key, "film.mkv", ""); rec.Code != http.StatusNotFound {
			t.Errorf("device %d: %d", device, rec.Code)
		}
		if h.hub.StopWatching(key) {
			t.Errorf("device %d: the page stopped it", device)
		}
	}
	if rec := h.watched("nonsense", mediaName, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a key that the hub did not make: %d", rec.Code)
	}
}

// A film that the browser plays is its file, which the browser seeks in.
func TestWatchFilmAsItIs(t *testing.T) {
	h := converting(t, 1, "aac")
	ctx := context.Background()
	viewer := h.hub.Viewer("192.0.2.10", "Mozilla/5.0")
	w, err := h.hub.WatchTitle(ctx, viewer, h.film, 0, CanPlay{Matroska: true})
	if err != nil {
		t.Fatal(err)
	}
	if w.List || w.File != "film.mkv" || w.Duration < 11 || w.Sound || w.Picture || w.Unplayed != "" || !strings.Contains(w.Holds, "h264") {
		t.Errorf("plays %+v", w)
	}
	rec := h.watched(w.Key, w.File, "bytes=100-199")
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 100 || !bytes.Equal(rec.Body.Bytes(), h.files.content[100:200]) {
		t.Errorf("a range: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	if rec := h.watched(w.Key, mediaName, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a playlist of it: %d", rec.Code)
	}
	if !h.hub.StopWatching(w.Key) {
		t.Error("it does not stop")
	}
}

// A film that the browser does not play goes through ffmpeg, and comes as
// HLS that grows as the browser asks, from the time asked for to its end.
func TestWatchFilmConverted(t *testing.T) {
	h := converting(t, 1, "ac3", "aac")
	if err := h.hub.UseTimeshift(filepath.Join(t.TempDir(), "timeshift")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	viewer := h.hub.Viewer("192.0.2.10", "Mozilla/5.0")
	if _, err := h.hub.WatchTitle(ctx, viewer, h.film, 0, CanPlay{Matroska: true}); !errors.Is(err, ErrNoHLS) {
		t.Errorf("a browser that does not play HLS: %v", err)
	}
	if n := len(h.hub.Streams()); n != 0 {
		t.Errorf("%d streams go on", n)
	}

	w, err := h.hub.WatchTitle(ctx, viewer, h.film, 0, CanPlay{HLS: true, Matroska: true})
	if err != nil {
		t.Fatalf("%v; the log:\n%s", err, h.logs.String())
	}
	if !w.List || !w.Sound || w.Picture || w.From != 0 || w.Duration < 11 {
		t.Errorf("plays %+v", w)
	}
	// The first playlist lists the title's start alone, though ffmpeg has
	// made more of it, and each segment asked for brings more.
	next, length := 0, 0.0
	for range 20 {
		rec := h.watched(w.Key, w.File, "")
		p := readMedia(t, strings.ReplaceAll(rec.Body.String(), "#EXT-X-ENDLIST\n", ""))
		if p.seq != 0 || p.target != 10 || len(p.names) > next+watchFirst {
			t.Fatalf("after %d segments, the playlist %+v", next, p)
		}
		for next < len(p.names) {
			if p.names[next] != strconv.Itoa(next)+".ts" {
				t.Fatalf("segments %v", p.names)
			}
			rec := h.watched(w.Key, p.names[next], "")
			if got := holds(t, rec.Body.Bytes()); got != "180p H.264, AAC" {
				t.Errorf("segment %d holds %s", next, got)
			}
			length += p.lengths[next]
			next++
		}
		if strings.Contains(rec.Body.String(), "#EXT-X-ENDLIST") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if length < 11.5 || length > 12.5 {
		t.Errorf("%d segments last %.1f s", next, length)
	}

	// From elsewhere in it, in place of the one before.
	again, err := h.hub.WatchTitle(ctx, viewer, h.film, 8, CanPlay{HLS: true})
	if err != nil {
		t.Fatalf("%v; the log:\n%s", err, h.logs.String())
	}
	if again.From != 8 {
		t.Errorf("from %v", again.From)
	}
	h.hub.StopWatching(w.Key)
	p := readMedia(t, strings.ReplaceAll(h.watched(again.Key, again.File, "").Body.String(), "#EXT-X-ENDLIST\n", ""))
	left := 0.0
	for _, l := range p.lengths {
		left += l
	}
	if left < 3.5 || left > 6.5 { // it starts at the keyframe at 8 s, or at the one before
		t.Errorf("from 8 s, %.1f s are left", left)
	}

	// A browser that has gone stops asking, and the title ends by itself.
	h.advance(idleTimeout + time.Second)
	waitFor(t, "the title to end", func() bool { return len(h.hub.Streams()) == 0 })
	if rec := h.watched(again.Key, again.File, ""); rec.Code != http.StatusNotFound {
		t.Errorf("after its end: %d", rec.Code)
	}
}

// ffmpeg makes a title no further than titleAhead past what the browser has
// asked for.
func TestWatchFilmIsMadeAsItIsAskedFor(t *testing.T) {
	ffmpeg := realFFmpeg(t)
	h := converting(t, 0, "ac3")
	h.files.mu.Lock()
	h.files.content = makeFilm(t, ffmpeg, 300, "160x90", "", "ac3")
	h.files.mu.Unlock()
	if err := h.hub.UseTimeshift(filepath.Join(t.TempDir(), "timeshift")); err != nil {
		t.Fatal(err)
	}
	w, err := h.hub.WatchTitle(context.Background(), h.hub.Viewer("192.0.2.10", "Mozilla/5.0"), h.film, 0, CanPlay{HLS: true})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := h.hub.verify(w.Key)
	f := h.hub.lookup(c.nonce).title
	made := func() time.Duration {
		waitFor(t, "ffmpeg to be ahead", func() bool { return f.ahead() > titleAhead })
		time.Sleep(100 * time.Millisecond)
		f.mu.Lock()
		defer f.mu.Unlock()
		last := f.segs[len(f.segs)-1].seq
		return time.Duration(last+1) * 2 * time.Second
	}
	if got := made(); got > titleAhead+30*time.Second {
		t.Errorf("%v are made before the browser has asked for any", got)
	}
	for i := range 20 {
		h.watched(w.Key, strconv.Itoa(i)+".ts", "")
	}
	if got := made(); got < 40*time.Second+titleAhead || got > 70*time.Second+titleAhead {
		t.Errorf("%v are made after the browser asked for 40 s", got)
	}
	h.hub.StopWatching(w.Key)
	waitFor(t, "ffmpeg to stop", func() bool { return h.hub.convertsRunning.Load() == 0 })
	h.hub.tuners.Wait()
}

func TestBrowserPlan(t *testing.T) {
	file := func(format, video string, sounds ...string) media.Info {
		info := media.Info{Format: format, Streams: []media.Stream{{Index: 0, Type: media.Video, Codec: video, BitDepth: 8, Width: 1920, Height: 1080}}}
		for i, s := range sounds {
			info.Streams = append(info.Streams, media.Stream{Index: i + 1, Type: media.Audio, Codec: s, Channels: 6})
		}
		return info
	}
	mp4, mkv := "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"
	for _, tt := range []struct {
		name     string
		info     media.Info
		matroska bool
		convert  bool
		tracks   int
	}{
		{"MP4", file(mp4, "h264", "aac"), false, false, 0},
		{"MP4 with Dolby Digital", file(mp4, "h264", "ac3", "aac"), false, true, 1},
		{"Matroska where the browser plays it", file(mkv, "h264", "aac"), true, false, 0},
		{"Matroska elsewhere", file(mkv, "h264", "aac"), false, true, 1},
		{"MPEG-TS", file("mpegts", "h264", "ac3"), true, true, 1},
		{"VP9 and Opus", file(mkv, "vp9", "opus"), true, false, 0},
	} {
		plan := media.Decide(tt.info, media.Browser(tt.matroska))
		if plan.Convert != tt.convert || len(plan.Tracks) != tt.tracks || plan.SoundCodec() != "aac" || plan.VideoNote != "" {
			t.Errorf("%s: %+v", tt.name, plan)
		}
	}
	if plan := media.Decide(file(mp4, "hevc", "aac"), media.Browser(true)); plan.Convert || plan.VideoNote == "" {
		t.Errorf("HEVC: %+v", plan)
	}
}
