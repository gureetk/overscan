// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// fakeWatching plays what the admin asks for, or fails with err, and writes
// down what it was asked.
type fakeWatching struct {
	plays hub.Watched
	err   error
	asked []string
}

func (f *fakeWatching) Viewer(address, agent string) int64 {
	f.asked = append(f.asked, "viewer "+address+" "+agent)
	return hub.PlayerBase + 1
}

func (f *fakeWatching) WatchChannel(_ context.Context, _ int64, e store.PlayableEntry) (hub.Watched, error) {
	f.asked = append(f.asked, "channel "+e.Name)
	w := f.plays
	if w.SourceID == 0 {
		w.SourceID = e.SourceID
	}
	return w, f.err
}

func (f *fakeWatching) WatchTitle(_ context.Context, _ int64, p store.PlayableItem, from float64, can hub.CanPlay) (hub.Watched, error) {
	f.asked = append(f.asked, fmt.Sprintf("%s %s from %v can %+v", p.Kind, p.Name, from, can))
	w := f.plays
	w.SourceID, w.From = p.SourceID, from
	return w, f.err
}

func (f *fakeWatching) ServeWatched(w http.ResponseWriter, _ *http.Request, key, name string) {
	f.asked = append(f.asked, "serve "+key+" "+name)
}

func (f *fakeWatching) StopWatching(key string) bool {
	f.asked = append(f.asked, "stop "+key)
	return true
}

// did returns what was asked since the last time.
func (f *fakeWatching) did() []string {
	out := f.asked
	f.asked = nil
	return out
}

// Watch here plays a channel in the page once its button is pressed, never
// before (D201).
func TestWatchAChannel(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	alpha := ta.entryIDs()["Alpha"]
	panel := fmt.Sprintf("/admin/lineup/channels/%d/edit", alpha)
	mustNotContain(t, "without the hub", ta.do("GET", panel, nil, c, "HX-Request", "true").Body.String(), "Watch here")
	if rec := ta.do("POST", fmt.Sprintf("/admin/watch/channels/%d", alpha), url.Values{"csrf": {h[1]}}, c); rec.Code != http.StatusNotFound {
		t.Errorf("without the hub: %d", rec.Code)
	}

	f := &fakeWatching{plays: hub.Watched{Key: "KEY", File: "hls.m3u8", List: true, Sound: true}}
	ta.UseWatching(f)
	place, post := fmt.Sprintf("watch-channels-%d", alpha), fmt.Sprintf("/admin/watch/channels/%d", alpha)
	for _, path := range []string{panel, fmt.Sprintf("/admin/lineup?edit=%d", alpha)} {
		mustContain(t, path, ta.do("GET", path, nil, c).Body.String(), `<div class="watch-place" id="`+place+`" hx-preserve></div>`,
			`hx-post="`+post+`" hx-target="#`+place+`"`)
	}
	if got := f.did(); len(got) != 0 {
		t.Errorf("a page that only shows the button asked for %q", got)
	}

	// The player takes its place in the page, once what played there has
	// stopped.
	form := url.Values{"csrf": {h[1]}, "can": {"hls"}, "stop": {"BEFORE"}}
	rec := ta.do("POST", post, form, c, "HX-Request", "true", "User-Agent", "Mozilla/5.0")
	page := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(page, "<html") {
		t.Fatalf("status %d: %s", rec.Code, page)
	}
	mustContain(t, "the player", page, `<section class="watch" data-watch="KEY" aria-label="Alpha">`, `<video src="/admin/watch/KEY/hls.m3u8" controls autoplay playsinline>`,
		"Using the only stream from main", "Its sound is converted for the browser.", `name="stop" value="KEY"`, `hx-target="#`+place+`"`)
	mustNotContain(t, "the player", page, `type="range"`, "/admin/settings/converting")
	if got, want := f.did(), []string{"stop BEFORE", "viewer 192.0.2.10 Mozilla/5.0", "channel Alpha"}; !reflect.DeepEqual(got, want) {
		t.Errorf("asked for %q, want %q", got, want)
	}

	// One that devices do not see plays too.
	if rec := ta.apiDo("PATCH", "lineup/channels", fmt.Sprintf(`{"ids": [%d], "visibility": "hidden"}`, alpha), c, h...); rec.Code != http.StatusOK {
		t.Fatalf("hide it: %d %s", rec.Code, rec.Body)
	}
	mustContain(t, "a hidden channel", ta.do("POST", post, form, c, "HX-Request", "true").Body.String(), `data-watch="KEY"`)

	// Without a script, on a page of its own, which leads back.
	f.did()
	rec = ta.do("POST", post, url.Values{"csrf": {h[1]}, "can": {""}}, c, "Referer", "http://example.com/admin/lineup?edit="+itoa(alpha))
	mustContain(t, "a page of its own", rec.Body.String(), "<title>Alpha – Overscan</title>", "<h1>Alpha</h1>", `data-watch="KEY"`,
		`<a href="/admin/lineup?edit=`+itoa(alpha)+`">Back</a>`, `name="back" value="/admin/lineup?edit=`+itoa(alpha)+`"`)
	if got := f.did(); len(got) != 2 {
		t.Errorf("asked for %q", got)
	}

	// Another one plays in its place, and what may not play.
	other, err := ta.st.AddSource(context.Background(), source.Settings{Name: "one", URL: "http://one.example/one.m3u", MaxConnections: 4})
	if err != nil {
		t.Fatal(err)
	}
	f.plays = hub.Watched{Key: "KEY", File: "hls.m3u8", List: true, SourceID: other, Unplayed: "HEVC", Unheard: "AC-3"}
	mustContain(t, "a backup", ta.do("POST", post, form, c, "HX-Request", "true").Body.String(), "Using 1 of 4 streams from one",
		"Its picture is HEVC, which not every browser plays. Its sound is AC-3, which not every browser plays.", `<a href="/admin/settings/converting">Converting</a>`)
	f.plays.Shared = true
	mustContain(t, "a channel that plays already", ta.do("POST", post, form, c, "HX-Request", "true").Body.String(),
		"It plays on a TV too, and uses no other stream from one")
}

// What does not play says why, in the page.
func TestWatchTroubles(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	f := &fakeWatching{}
	ta.UseWatching(f)
	alpha := ta.entryIDs()["Alpha"]
	post := fmt.Sprintf("/admin/watch/channels/%d", alpha)
	for _, tt := range []struct {
		err    error
		status int
		says   string
	}{
		{hub.ErrLimit, 503, `main sends one stream at a time, and it is in use. <a href="/admin/">Home</a> shows what plays`},
		{hub.ErrBusy, 503, "this server converts as many streams as it may at once. <a "},
		{hub.ErrCannotWatch, 406, "It cannot play in a browser."},
		{&hub.AnswerError{Status: 403}, 502, "main refused it: 403 Forbidden."},
		{&hub.AnswerError{Status: 599}, 502, "main refused it: 599."},
		{&hub.AnswerError{}, 502, "main cannot be reached."},
		{hub.ErrSilent, 502, "main sent nothing that plays."},
		{fmt.Errorf("%w: gone", hub.ErrNoLink), 502, "main gave no address for it."},
		{errors.New("something else"), 502, "It did not start. The server&#39;s log says why."},
	} {
		f.err = tt.err
		rec := ta.do("POST", post, url.Values{"csrf": {h[1]}, "can": {"hls"}}, c, "HX-Request", "true")
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.says) || !strings.Contains(rec.Body.String(), `role="alert"`) ||
			strings.Contains(rec.Body.String(), "<video") {
			t.Errorf("%v: %d %s", tt.err, rec.Code, rec.Body)
		}
	}
	f.err = nil
	f.did()

	// A browser that does not play HLS starts no channel.
	rec := ta.do("POST", post, url.Values{"csrf": {h[1]}, "can": {"neither"}}, c, "HX-Request", "true")
	mustContain(t, "another browser", rec.Body.String(), "This browser does not play it by itself.")
	if got := f.did(); rec.Code != http.StatusNotAcceptable || len(got) != 1 {
		t.Errorf("another browser: %d, asked for %q", rec.Code, got)
	}

	// What is not there, or whose source is off.
	mustContain(t, "no such channel", ta.do("POST", "/admin/watch/channels/9999", url.Values{"csrf": {h[1]}}, c, "HX-Request", "true").Body.String(),
		"This channel is not there any more, or its source is off.")
	if err := ta.st.SetSourceEnabled(context.Background(), ta.sourceID("main"), false); err != nil {
		t.Fatal(err)
	}
	if rec := ta.do("POST", post, url.Values{"csrf": {h[1]}}, c, "HX-Request", "true"); rec.Code != http.StatusNotFound {
		t.Errorf("its source is off: %d", rec.Code)
	}
	if got := f.did(); len(got) != 0 {
		t.Errorf("asked for %q", got)
	}
}

// The browser's player gets what it asks for only with a session, and the
// page stops what it plays.
func TestWatchServesAndStops(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	f := &fakeWatching{}
	ta.UseWatching(f)
	if rec := ta.do("GET", "/admin/watch/KEY/3.ts", nil, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("without a session: %d", rec.Code)
	}
	if rec := ta.do("GET", "/admin/watch/KEY/3.ts", nil, c); rec.Code != http.StatusOK {
		t.Errorf("a segment: %d", rec.Code)
	}
	if rec := ta.do("POST", "/admin/watch/stop", url.Values{"stop": {"KEY"}}, c); rec.Code != http.StatusForbidden {
		t.Errorf("without the token: %d", rec.Code)
	}
	if rec := ta.do("POST", "/admin/watch/stop", url.Values{"stop": {"KEY"}}, c, append(h, "HX-Request", "true")...); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("stop: %d %s", rec.Code, rec.Body)
	}
	for back, want := range map[string]string{"/admin/movies/titles/4": "/admin/movies/titles/4", "https://elsewhere.example/": "/admin/"} {
		rec := ta.do("POST", "/admin/watch/stop", url.Values{"csrf": {h[1]}, "stop": {"KEY"}, "back": {back}}, c)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Errorf("stop, back to %s: %d %s", back, rec.Code, rec.Header().Get("Location"))
		}
	}
	if got, want := f.did(), []string{"serve KEY 3.ts", "stop KEY", "stop KEY", "stop KEY"}; !reflect.DeepEqual(got, want) {
		t.Errorf("asked for %q, want %q", got, want)
	}
}

// A film plays from its panel, and an episode of a series, which the panel
// lists by season; the page moves in what the server makes as it plays.
func TestWatchATitle(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	f := &fakeWatching{plays: hub.Watched{Key: "KEY", File: "film.mp4", Duration: 6000}}
	ta.UseWatching(f)
	film, coast := ta.titleIDs(store.KindMovie)["Quiet Harbour"], ta.titleIDs(store.KindSeries)["Coastline"]
	mustContain(t, "a film", ta.do("GET", fmt.Sprintf("/admin/movies/titles/%d", film), nil, c, "HX-Request", "true").Body.String(),
		fmt.Sprintf(`hx-post="/admin/watch/titles/%d"`, film), fmt.Sprintf(`id="watch-titles-%d"`, film))
	mustNotContain(t, "a series without episodes", ta.do("GET", fmt.Sprintf("/admin/series/titles/%d", coast), nil, c, "HX-Request", "true").Body.String(), "Watch here")
	if err := ta.st.SetSeriesDetails(context.Background(), coast, store.TitleDetails{}, []store.LibraryEpisode{
		{Key: "e0", Season: 0, Number: 1, Name: "Making of"}, {Key: "e1", Season: 1, Number: 1, Name: "Pilot"}, {Key: "e2", Season: 1, Number: 2}}, ta.clock); err != nil {
		t.Fatal(err)
	}
	episodes, err := ta.st.Episodes(context.Background(), coast)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a series", ta.do("GET", fmt.Sprintf("/admin/series/titles/%d", coast), nil, c, "HX-Request", "true").Body.String(),
		`<optgroup label="Specials">`, `<optgroup label="Season 1">`, fmt.Sprintf(`<option value="%d">S1 E1, Pilot</option><option value="%d">S1 E2</option>`, episodes[1].ID, episodes[2].ID))
	f.did()

	post := fmt.Sprintf("/admin/watch/titles/%d", film)
	page := ta.do("POST", post, url.Values{"csrf": {h[1]}, "can": {"hls matroska"}, "from": {"90.5"}}, c, "HX-Request", "true").Body.String()
	mustContain(t, "a film's own file", page, `src="/admin/watch/KEY/film.mp4#t=90.5"`, "From films", `<input type="hidden" name="from" value="90.5" data-from="0">`)
	mustNotContain(t, "a film's own file", page, `type="range"`)
	f.plays = hub.Watched{Key: "KEY", File: "hls.m3u8", List: true, Duration: 6000, Picture: true, Sound: true}
	page = ta.do("POST", post, url.Values{"csrf": {h[1]}, "from": {"3725"}}, c, "HX-Request", "true").Body.String()
	mustContain(t, "a film that is converted", page, `src="/admin/watch/KEY/hls.m3u8"`, `max="6000" step="1" value="3725" data-from="3725"`,
		"<output>1:02:05</output> of 1:40:00", "Its picture and sound are converted for the browser.")
	series := fmt.Sprintf("/admin/watch/titles/%d", coast)
	page = ta.do("POST", series, url.Values{"csrf": {h[1]}, "episode": {itoa(episodes[2].ID)}, "from": {"NaN"}}, c, "HX-Request", "true").Body.String()
	mustContain(t, "an episode", page, `aria-label="Coastline S1 E2"`, fmt.Sprintf(`name="episode" value="%d"`, episodes[2].ID))
	var got []string
	for _, s := range f.did() {
		if !strings.HasPrefix(s, "viewer") {
			got = append(got, s)
		}
	}
	if want := []string{"movie Quiet Harbour from 90.5 can {HLS:true Matroska:true}", "movie Quiet Harbour from 3725 can {HLS:true Matroska:false}",
		"episode Coastline S1 E2 from 0 can {HLS:true Matroska:false}"}; !reflect.DeepEqual(got, want) {
		t.Errorf("asked for %q, want %q", got, want)
	}

	for name, form := range map[string]url.Values{"a series as a film": {}, "another series' episode": {"episode": {"9999"}}} {
		form.Set("csrf", h[1])
		if rec := ta.do("POST", series, form, c, "HX-Request", "true"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "is not there any more") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := ta.do("POST", post, url.Values{"csrf": {h[1]}, "episode": {itoa(episodes[1].ID)}}, c, "HX-Request", "true"); rec.Code != http.StatusNotFound {
		t.Errorf("an episode of something else: %d", rec.Code)
	}
}

// The guide offers to watch what is on now, and nothing else; Home says that
// the admin's page plays.
func TestWatchFromTheGuideAndHome(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _ := ta.withLineup()
	ta.UseWatching(&fakeWatching{})
	ta.clock = time.Date(2026, 11, 13, 20, 42, 0, 0, time.UTC)
	ta.withProgrammes(guideHour{"Alpha", -12, 18, "Newsline"}, guideHour{"Alpha", 18, 78, "Harbour Tonight"}, guideHour{"Alpha", -60, -12, "Quiz of the Isles"})
	alpha := ta.entryIDs()["Alpha"]
	for minutes, offers := range map[int]bool{-60: false, -12: true, 18: false} {
		page := ta.do("GET", "/admin/lineup/guide/programme?"+ta.tvAt(alpha, minutes), nil, c, "HX-Request", "true").Body.String()
		if strings.Contains(page, "Watch here") != offers || strings.Contains(page, `class="watch-place"`) != offers {
			t.Errorf("what starts at %d minutes: %s", minutes, page)
		}
	}

	ta.UseStreams(fakeStreams{{ID: "s1", Kind: hub.PlaysChannel, DeviceID: hub.PlayerBase + 1, EntryID: alpha, SourceID: ta.sourceID("main"), Source: "main",
		Channel: "Alpha", Player: "The admin's page at 192.0.2.10", Started: ta.clock, Playing: true}})
	mustContain(t, "Home", ta.home(c), "The admin&#39;s page at 192.0.2.10", "Watch here", "Newsline")
}

// A channel made here plays from its own page.
func TestWatchAChannelMadeHere(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, _, ids := ta.withOwnLibrary()
	ta.UseWatching(&fakeWatching{plays: hub.Watched{Key: "KEY", File: "hls.m3u8", List: true}})
	ctx := context.Background()
	id, err := ta.st.AddOwnChannel(ctx, store.OwnChannel{Name: "Film Night", Profile: "h264-720p", Rate: store.OwnRate25}, ta.clock)
	if err != nil {
		t.Fatal(err)
	}
	entry := ta.entryIDs()["Film Night"]
	page := fmt.Sprintf("/admin/channels/%d", id)
	mustNotContain(t, "its page while it plays nothing", ta.do("GET", page, nil, c).Body.String(), "Watch here")
	if err := ta.st.SetOwnPicks(ctx, id, []store.OwnPick{{Kind: "series", TitleID: ids["Coastline"]}}, ta.clock); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "its page", ta.do("GET", page, nil, c).Body.String(), fmt.Sprintf(`hx-post="/admin/watch/channels/%d"`, entry))
	mustContain(t, "its player", ta.do("POST", fmt.Sprintf("/admin/watch/channels/%d", entry), url.Values{"csrf": {csrf}}, c, "HX-Request", "true").Body.String(),
		"Made here, so it uses no source&#39;s stream")
}
