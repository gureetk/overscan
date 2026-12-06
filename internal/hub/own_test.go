// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"overscan.gureet.ca/internal/playout"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streamprofile"
	"overscan.gureet.ca/internal/tsinfo"
)

// ownHarness is a hub with a folder of three short films that differ in
// size and sound, and a channel of the household's own that plays them in
// turn, laid out by a playout manager, in software.
type ownHarness struct {
	*harness
	st      *store.Store
	manager *playout.Manager
	entry   store.PlayableEntry
	ownID   int64
}

func newOwnHarness(t *testing.T, transcodes int) *ownHarness {
	t.Helper()
	ffmpeg, ffprobe := realFFmpeg(t), realFFprobe(t)
	ctx := context.Background()
	dir := t.TempDir()
	clips := map[string][]string{
		"Quiet Harbour (2020)/Quiet Harbour.mkv": {"-f", "lavfi", "-i", "testsrc2=s=320x180:r=24000/1001:d=3",
			"-f", "lavfi", "-i", "sine=f=440:r=44100:d=3", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest"},
		"Long Field (2021)/Long Field.mkv": {"-f", "lavfi", "-i", "testsrc=s=480x360:r=25:d=3",
			"-f", "lavfi", "-i", "sine=f=660:r=48000:d=3", "-ac", "6", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest"},
		"Old Reel (1950)/Old Reel.mkv": {"-f", "lavfi", "-i", "smptebars=s=352x288:r=25:d=3", "-c:v", "mpeg2video"},
	}
	for name, args := range clips {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(ffmpeg, append(append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, args...), path)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("making %s: %v\n%s", name, err, out)
		}
	}

	h := &ownHarness{harness: &harness{t: t, logs: &syncBuffer{}, entries: map[string]store.PlayableEntry{}}}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(secrets.NewRandomBox())
	t.Cleanup(func() { _ = st.Close() })
	approveDevices(t, st)
	h.st = st
	folder, err := st.AddSource(ctx, source.Settings{Name: "films", Type: source.TypeFolder, URL: dir})
	if err != nil {
		t.Fatal(err)
	}
	var titles []store.LibraryTitle
	for _, name := range []string{"Quiet Harbour (2020)/Quiet Harbour.mkv", "Long Field (2021)/Long Field.mkv", "Old Reel (1950)/Old Reel.mkv"} {
		titles = append(titles, store.LibraryTitle{Key: name, Category: "folder", Name: strings.SplitN(name, " (", 2)[0], Container: "mkv"})
	}
	if _, err := st.ApplyLibrary(ctx, folder, store.KindMovie, []store.LibraryCategory{{Key: "folder", Name: "films"}}, titles, time.Now()); err != nil {
		t.Fatal(err)
	}
	small := streamprofile.Profile{Name: "small", Made: true, Codec: streamprofile.H264, MaxLines: 576,
		Quality: streamprofile.Low, FrameRate: streamprofile.RateSource, Sound: streamprofile.SoundAAC}
	if err := st.AddTranscodeProfile(ctx, small); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTranscodes(ctx, transcodes); err != nil {
		t.Fatal(err)
	}
	if h.ownID, err = st.AddOwnChannel(ctx, store.OwnChannel{Name: "Evening Films", Profile: "small", Rate: store.OwnRate25}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	rows, _, err := st.TitlePage(ctx, store.KindMovie, 0, "", "", 0, 10, true, store.EverySource)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		ids[r.Name] = r.ID
	}
	if err := st.SetOwnPicks(ctx, h.ownID, []store.OwnPick{{Kind: store.PickFilm, TitleID: ids["Quiet Harbour"]},
		{Kind: store.PickFilm, TitleID: ids["Long Field"]}, {Kind: store.PickFilm, TitleID: ids["Old Reel"]}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ownSource, _, err := st.OwnSource(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lineup, err := st.LineupChannels(ctx, store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range lineup {
		if c.SourceID == ownSource {
			if h.entry, err = st.PlayableEntry(ctx, c.EntryID); err != nil {
				t.Fatal(err)
			}
		}
	}
	h.entries["Evening Films"] = h.entry

	log := slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h.hub = New(st, log, "test", map[int64]Source{folder: {Name: "films"}})
	h.hub.UseFFmpeg(ffmpeg, RepairSet)
	h.hub.UseFFprobe(ffprobe)
	h.hub.UseEncoder(Encoder{H264: true})
	if err := h.hub.UseTimeshift(filepath.Join(t.TempDir(), "timeshift")); err != nil {
		t.Fatal(err)
	}
	h.hub.UseOwnSource(ownSource, store.OwnSourceName)
	h.manager = playout.New(st, log, nil, filepath.Join(t.TempDir(), "cards"))
	h.manager.UseMeasurer(h.hub)
	h.hub.UseOwnChannels(h.manager)
	// The folder's films are measured, and the schedule laid out from now.
	h.manager.Round(ctx)
	h.front = httptest.NewServer(h.hub)
	t.Cleanup(h.front.Close)
	runCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.hub.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return h
}

// watch plays the channel's link for a while and returns what came.
func watch(t *testing.T, link string, d time.Duration) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s: %s", resp.Status, b)
	}
	var out bytes.Buffer
	_, _ = io.Copy(&out, resp.Body)
	return out.Bytes()
}

// TestOwnChannelPlaysThroughJoins plays a channel of the household's own on
// two screens at once for long enough to pass two joins: one transcode
// makes it for both, its stream keeps one clock and its counters through
// the joins, and nothing runs once both screens leave.
func TestOwnChannelPlaysThroughJoins(t *testing.T) {
	h := newOwnHarness(t, 2)
	items, err := h.st.OwnItems(context.Background(), h.ownID)
	if err != nil || len(items) != 3 || !items[0].Measured || items[0].Length < 2.9 {
		t.Fatalf("the films as measured: %+v, %v", items, err)
	}
	first := h.front.URL + h.hub.Link(7, h.entry)
	second := h.front.URL + h.hub.Link(8, h.entry)
	got := make(chan []byte, 1)
	go func() { got <- watch(t, second, 6500*time.Millisecond) }()
	time.Sleep(500 * time.Millisecond)
	a := watch(t, first, 6*time.Second)
	b := <-got
	for i, stream := range [][]byte{a, b} {
		an := tsinfo.New(func() time.Duration { return 0 })
		an.Write(stream)
		rep := an.Report()
		if !rep.TS || rep.Lost != 0 || rep.Discontinuities != 0 {
			t.Errorf("screen %d: ts %v, lost %d, discontinuities %d", i, rep.TS, rep.Lost, rep.Discontinuities)
		}
		if rep.Clock == nil || len(rep.Clock.Jumps) != 0 || rep.Clock.Covered < 4*time.Second {
			t.Errorf("screen %d's clock: %+v", i, rep.Clock)
		}
		if len(rep.Streams) != 2 || rep.Streams[0].Codec != "H.264" || rep.Streams[1].Codec != "AAC" {
			t.Errorf("screen %d's streams: %+v", i, rep.Streams)
		}
	}
	logs := h.logs.String()
	if n := strings.Count(logs, "a channel of the household's own plays, made by one transcode"); n != 1 {
		t.Errorf("%d playouts started, want 1\n%s", n, logs)
	}
	if n := strings.Count(logs, "a channel of the household's own plays a programme"); n < 2 {
		t.Errorf("%d programmes played, want at least 2\n%s", n, logs)
	}
	if !strings.Contains(logs, "shared_by=2") {
		t.Errorf("the second screen did not share the first's tuner\n%s", logs)
	}
	if strings.Contains(logs, "level=WARN") || strings.Contains(logs, "level=ERROR") {
		t.Errorf("warnings in the log\n%s", logs)
	}
	streams := h.hub.Streams()
	if len(streams) != 2 || !streams[0].Own || streams[0].Profile != "small" || !streams[0].Transcoded {
		t.Errorf("the admin's streams: %+v", streams)
	}

	// Both screens left: after the grace, the tuner and its transcode end.
	deadline := time.Now().Add(reconnectGrace + 20*time.Second)
	for {
		h.hub.mu.Lock()
		h.hub.sweep(h.hub.now().Add(reconnectGrace + time.Second))
		h.hub.mu.Unlock()
		h.hub.encodeMu.Lock()
		running := len(h.hub.encodes)
		h.hub.encodeMu.Unlock()
		if running == 0 && len(h.hub.Streams()) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still running: %d transcodes, %+v", running, h.hub.Streams())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestOwnChannelFull starts a channel of the household's own while the
// server transcodes as many streams as it may: it does not start, and says
// so.
func TestOwnChannelFull(t *testing.T) {
	h := newOwnHarness(t, 1)
	if !h.hub.takeEncode(99, 1) {
		t.Fatal("cannot take the one transcode")
	}
	resp := get(t, h.front.URL+h.hub.Link(7, h.entry))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status %s, want 503", resp.Status)
	}
	if !strings.Contains(h.logs.String(), "a channel of the household's own cannot start: the server transcodes as many streams as it may") {
		t.Errorf("the log does not say why\n%s", h.logs.String())
	}
	h.hub.endEncode(99)
}

// Screens that ask at once for a channel of the household's own that does
// not play yet share its one playout, where the server may run only that
// one transcode: neither is refused for the other's.
func TestOwnChannelStartsOnceForScreensAtOnce(t *testing.T) {
	h := newOwnHarness(t, 1)
	// A request that is about to start the channel waits for the other
	// to come as far, if it can.
	var starting atomic.Int32
	both := make(chan struct{})
	h.hub.ownStarts = func() {
		if starting.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(300 * time.Millisecond):
		}
	}
	devices := []int64{5, 7}
	statuses := make([]int, len(devices))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var answered, done sync.WaitGroup
	for i, device := range devices {
		answered.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.front.URL+h.hub.Link(device, h.entry), nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				answered.Done()
				return
			}
			defer resp.Body.Close()
			statuses[i] = resp.StatusCode
			answered.Done()
			_, _ = io.Copy(io.Discard, resp.Body)
		}()
	}
	answered.Wait()
	for i, status := range statuses {
		if status != http.StatusOK {
			t.Errorf("the screen of device %d was answered %d, want 200", devices[i], status)
		}
	}
	if !t.Failed() {
		h.waitScreens(devices...)
	}
	if n := starting.Load(); n != 1 {
		t.Errorf("%d requests started the channel, want 1", n)
	}
	cancel()
	done.Wait()
}

// jellyfinFile serves one file at every address, as a Jellyfin server's
// static stream does, and counts the requests that it answers at once.
// Held, it sends the start of the file and then waits for the request to
// end, as a long film does.
type jellyfinFile struct {
	path string

	mu        sync.Mutex
	now, most int
	asked     int
	held      bool
}

func (j *jellyfinFile) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	j.mu.Lock()
	j.now++
	j.asked++
	j.most = max(j.most, j.now)
	held := j.held
	j.mu.Unlock()
	// A request counts until its client has gone, or it is answered: a
	// handler still writing to a client that went away does not count as
	// a request at once with the client's next.
	var once sync.Once
	leave := func() {
		once.Do(func() {
			j.mu.Lock()
			j.now--
			j.mu.Unlock()
		})
	}
	defer leave()
	stop := context.AfterFunc(r.Context(), leave)
	defer stop()
	if !held {
		http.ServeFile(w, r, j.path)
		return
	}
	b, _ := os.ReadFile(j.path)
	w.Header().Set("Content-Type", "video/x-matroska")
	w.Write(b[:min(len(b), 32<<10)])
	w.(http.Flusher).Flush()
	<-r.Context().Done()
}

func (j *jellyfinFile) counts() (asked, most int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.asked, j.most
}

// watchUntil plays a link until done says so, or for at most d, and
// reports whether done did.
func watchUntil(t *testing.T, link string, d time.Duration, done func() bool) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s", resp.Status)
	}
	go io.Copy(io.Discard, resp.Body)
	for ctx.Err() == nil {
		if done() {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return done()
}

// TestOwnChannelKeepsToItsSourcesLimit plays a channel whose list starts
// with a Jellyfin server's film, from a source that allows one stream at
// once: the film, whose length the server gives, is read and played
// through that one stream, never two at once; and while a box plays a
// film of that server, the channel shows its card for the film's time,
// rather than pass the limit.
func TestOwnChannelKeepsToItsSourcesLimit(t *testing.T) {
	h := newOwnHarness(t, 2)
	ctx := context.Background()
	clip := filepath.Join(t.TempDir(), "silver.mkv")
	cmd := exec.Command(realFFmpeg(t), "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=s=640x360:r=30000/1001:d=3", "-f", "lavfi", "-i", "sine=f=550:r=48000:d=3",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest", clip)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making the film: %v\n%s", err, out)
	}
	jf := &jellyfinFile{path: clip}
	server := httptest.NewServer(jf)
	t.Cleanup(server.Close)
	jelly, err := h.st.AddSource(ctx, source.Settings{Name: "server", Type: source.TypeJellyfin, URL: server.URL,
		Password: "0123456789abcdef0123456789abcdef", MaxConnections: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.ApplyLibrary(ctx, jelly, store.KindMovie, []store.LibraryCategory{{Key: "lib", Name: "Films"}},
		[]store.LibraryTitle{{Key: "a1b2c3", Category: "lib", Name: "Silver Tide", Container: "mkv"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	found, err := h.st.OwnTitleChoices(ctx, "Silver Tide", 1)
	if err != nil || len(found) != 1 {
		t.Fatalf("Silver Tide: %+v, %v", found, err)
	}
	silver := found[0].ID
	if err := h.st.SetMovieDetails(ctx, silver, store.TitleDetails{Duration: 3}, "mkv", time.Now()); err != nil {
		t.Fatal(err)
	}
	ch, err := h.st.OwnChannel(ctx, h.ownID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetOwnPicks(ctx, h.ownID, append([]store.OwnPick{{Kind: store.PickFilm, TitleID: silver}}, ch.Picks...), time.Now()); err != nil {
		t.Fatal(err)
	}
	sources := map[int64]Source{jelly: {Name: "server", MaxConnections: 1}}
	list, err := h.st.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.Name == "films" {
			sources[s.ID] = Source{Name: "films"}
		}
	}
	h.hub.SetSources(sources)
	h.manager.Round(ctx)
	items, err := h.st.OwnItems(ctx, h.ownID)
	// The server's film is not measured in the background: the server
	// gives its length.
	if err != nil || len(items) != 4 || items[0].Name != "Silver Tide" || items[0].Measured || items[0].Length != 3 {
		t.Fatalf("the films as measured: %+v, %v", items, err)
	}
	if asked, _ := jf.counts(); asked != 0 {
		t.Errorf("the server's film was read %d times before it played", asked)
	}

	// The film plays in its turn, through the source's one stream.
	played := func() bool {
		return strings.Contains(h.logs.String(), `a channel of the household's own plays a programme" channel="Evening Films" title="Silver Tide"`)
	}
	if !watchUntil(t, h.front.URL+h.hub.Link(7, h.entry), 20*time.Second, played) {
		t.Fatalf("Silver Tide did not play in a round of the list\n%s", h.logs.String())
	}
	// ffmpeg asks for the file just after the log says that it plays.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		asked, most := jf.counts()
		if asked >= 2 && most == 1 {
			break
		}
		if most > 1 || time.Now().After(deadline) {
			t.Fatalf("the server answered %d requests, %d at once at most; want 2 or more, one at a time", asked, most)
		}
	}

	// A box plays a film of the server, which takes its one stream: the
	// channel shows its card for Silver Tide's time.
	jf.mu.Lock()
	jf.held = true
	jf.mu.Unlock()
	item, err := h.st.PlayableMovie(ctx, silver)
	if err != nil {
		t.Fatal(err)
	}
	boxCtx, stopBox := context.WithCancel(ctx)
	defer stopBox()
	// While the channel plays Silver Tide, the box finds the source full;
	// once the channel has gone on to the folder's films, it plays.
	var resp *http.Response
	busy := 0
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		req, _ := http.NewRequestWithContext(boxCtx, http.MethodGet, h.front.URL+h.hub.ItemLink(9, item), nil)
		if resp, err = http.DefaultClient.Do(req); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
			break
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || time.Now().After(deadline) {
			t.Fatalf("the box's film: %s", resp.Status)
		}
		busy++
	}
	defer resp.Body.Close()
	t.Logf("the box found the source full %d times while the channel played its film", busy)
	carded := func() bool {
		return strings.Contains(h.logs.String(), "the source of a programme of a channel of the household's own has no free connection; its card plays for its time")
	}
	if !watchUntil(t, h.front.URL+h.hub.Link(8, h.entry), 20*time.Second, carded) {
		t.Fatalf("the channel did not show its card while the source was full\n%s", h.logs.String())
	}
	if _, most := jf.counts(); most != 1 {
		t.Errorf("the server answered %d requests at once", most)
	}
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(h.logs.String(),
		`a channel of the household's own shows its card" channel="Evening Films"`); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the log does not say that the card plays\n%s", h.logs.String())
		}
	}
}

// stuckSchedule says that a programme whose file has gone is on for six
// seconds from base, then another, and cannot draw the card.
type stuckSchedule struct {
	base  time.Time
	mu    sync.Mutex
	asked []time.Duration // when the second programme was asked for, after base
	cards int
}

func (s *stuckSchedule) At(ctx context.Context, channel int64, t time.Time) (store.OwnProgramme, bool, time.Time, error) {
	first := store.OwnProgramme{Start: s.base, Stop: s.base.Add(6 * time.Second), TitleID: 1 << 40, Name: "Quiet Harbour"}
	if t.Before(first.Stop) {
		return first, true, first.Stop, nil
	}
	s.mu.Lock()
	s.asked = append(s.asked, time.Since(s.base))
	s.mu.Unlock()
	second := store.OwnProgramme{Start: first.Stop, Stop: first.Stop.Add(time.Minute), TitleID: 1<<40 + 1, Name: "Long Field"}
	return second, true, second.Stop, nil
}

func (s *stuckSchedule) Card(ctx context.Context, channel int64, f playout.Form) (string, error) {
	s.mu.Lock()
	s.cards++
	s.mu.Unlock()
	return "", errors.New("no card")
}

// A channel whose programme cannot play, and whose card cannot be drawn,
// tries the card again while the programme lasts, and goes on to the next
// programme only as its time nears, not at once.
func TestOwnChannelTriesTheCardAgain(t *testing.T) {
	was := ownRetry
	ownRetry = 200 * time.Millisecond
	t.Cleanup(func() { ownRetry = was })
	h := newOwnHarness(t, 2)
	sched := &stuckSchedule{base: time.Now()}
	h.hub.UseOwnChannels(sched)

	ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.front.URL+h.hub.Link(7, h.entry), nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	sched.mu.Lock()
	asked, cards := append([]time.Duration{}, sched.asked...), sched.cards
	sched.mu.Unlock()
	// The playout runs ownLead ahead of the clock, so the second programme
	// is asked for three seconds before its time.
	if len(asked) == 0 || asked[0] < 6*time.Second-ownLead-500*time.Millisecond {
		t.Errorf("the next programme was asked for at %v after the first began, want about %v", asked, 6*time.Second-ownLead)
	}
	if cards < 5 {
		t.Errorf("the card was tried %d times while the programme lasted", cards)
	}

	// The screen left: after the grace, the playout ends.
	deadline := time.Now().Add(20 * time.Second)
	for len(h.hub.Streams()) > 0 {
		h.hub.mu.Lock()
		h.hub.sweep(h.hub.now().Add(reconnectGrace + time.Second))
		h.hub.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("still running: %+v", h.hub.Streams())
		}
		time.Sleep(100 * time.Millisecond)
	}
	h.hub.encodeMu.Lock()
	for len(h.hub.encodes) > 0 {
		h.hub.encodeMu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the playout's transcode is still taken")
		}
		time.Sleep(100 * time.Millisecond)
		h.hub.encodeMu.Lock()
	}
	h.hub.encodeMu.Unlock()
}

// screen plays a link until the function that it returns is called.
func screen(link string) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// A connection of its own, used once: Go's client sends a GET again, by
	// itself, when a connection that it reused is closed before the answer
	// begins, as the hub does when it ends a screen, and the second request
	// would be a screen of its own.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	go func() {
		defer close(done)
		defer client.CloseIdleConnections()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()
	return func() { cancel(); <-done }
}

// waitScreens waits until the channel's screens are those of devices, in
// any order.
func (h *ownHarness) waitScreens(devices ...int64) {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var got []int64
		for _, s := range h.hub.Streams() {
			if s.Own && s.DeviceID != 0 {
				got = append(got, s.DeviceID)
			}
		}
		slices.Sort(got)
		want := slices.Sorted(slices.Values(devices))
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the channel's screens are those of %v, want %v\n%s", got, want, h.logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The screens of a channel of the household's own follow what changes
// after they start: an account that no longer uses a source of what the
// channel plays, a channel that comes to play from a source that an
// account does not use, and a channel that is removed (D161).
func TestOwnChannelScreensFollowChanges(t *testing.T) {
	h := newOwnHarness(t, 2)
	ctx := context.Background()
	sources, err := h.st.OwnSources(ctx, h.ownID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("the channel's sources: %v, %v", sources, err)
	}
	films, builtIn := sources[0], h.entry.SourceID
	sam, devs := h.accountDevices("Sam", 0, "00:1A:79:00:00:01", "00:1A:79:00:00:02")
	both := store.Sources{Only: true, IDs: []int64{films, builtIn}}
	if err := h.st.SetAccountSources(ctx, sam, both); err != nil {
		t.Fatal(err)
	}

	// Sam no longer uses the folder: Sam's screen ends.
	stop := screen(h.front.URL + h.hub.Link(devs[0], h.entry))
	defer stop()
	h.waitScreens(devs[0])
	builtInOnly := store.Sources{Only: true, IDs: []int64{builtIn}}
	if err := h.st.SetAccountSources(ctx, sam, builtInOnly); err != nil {
		t.Fatal(err)
	}
	if n := h.hub.StopSources(sam, builtInOnly, "the account no longer uses the stream's source"); n != 1 {
		t.Errorf("StopSources ended %d screens, want 1", n)
	}
	h.waitScreens()
	stop()

	// The channel comes to play from a folder that Sam does not use: Sam's
	// screen ends, and one of no account plays on.
	if err := h.st.SetAccountSources(ctx, sam, both); err != nil {
		t.Fatal(err)
	}
	stopSam := screen(h.front.URL + h.hub.Link(devs[1], h.entry))
	defer stopSam()
	stopOther := screen(h.front.URL + h.hub.Link(7, h.entry))
	defer stopOther()
	h.waitScreens(devs[1], 7)
	more, err := h.st.AddSource(ctx, source.Settings{Name: "more", Type: source.TypeFolder, URL: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.ApplyLibrary(ctx, more, store.KindMovie, []store.LibraryCategory{{Key: "folder", Name: "more"}},
		[]store.LibraryTitle{{Key: "Silver Tide (2019)/Silver Tide.mkv", Category: "folder", Name: "Silver Tide", Container: "mkv"}},
		time.Now()); err != nil {
		t.Fatal(err)
	}
	ch, err := h.st.OwnChannel(ctx, h.ownID)
	if err != nil {
		t.Fatal(err)
	}
	found, err := h.st.OwnTitleChoices(ctx, "Silver Tide", 1)
	if err != nil || len(found) != 1 {
		t.Fatalf("the new film: %v, %v", found, err)
	}
	if err := h.st.SetOwnPicks(ctx, h.ownID, append(ch.Picks, store.OwnPick{Kind: store.PickFilm, TitleID: found[0].ID}), time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := h.hub.OwnChanged(ctx, h.ownID); n != 1 {
		t.Errorf("OwnChanged ended %d screens, want Sam's\n%s", n, h.logs.String())
	}
	h.waitScreens(7)

	// The channel is removed: its last screen ends, and its tuner with it.
	if err := h.st.RemoveOwnChannel(ctx, h.ownID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := h.hub.OwnChanged(ctx, h.ownID); n != 1 {
		t.Errorf("OwnChanged ended %d screens of the removed channel, want 1\n%s", n, h.logs.String())
	}
	if streams := h.hub.Streams(); len(streams) != 0 {
		t.Errorf("streams of the removed channel: %+v", streams)
	}
	if !strings.Contains(h.logs.String(), `reason="the channel was removed"`) {
		t.Errorf("the log does not say why:\n%s", h.logs.String())
	}
}

// The headers alone of an own channel's playlist are refused as a request
// for the playlist is: the channel plays as one stream.
func TestHeadersOfAnOwnChannelsPlaylist(t *testing.T) {
	h := newOwnHarness(t, 0)
	link := h.front.URL + strings.TrimSuffix(h.hub.Link(7, h.entry), ".ts") + ".m3u8"
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequest(method, link, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s of the playlist: %s, want 404", method, resp.Status)
		}
	}
}
