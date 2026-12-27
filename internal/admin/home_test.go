// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/store"
)

func (ta *testAdmin) home(c *http.Cookie) string {
	ta.t.Helper()
	rec := ta.do("GET", "/admin/", nil, c)
	if rec.Code != http.StatusOK {
		ta.t.Fatalf("Home: status %d, %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// Home names what needs the administrator, and lets a device in or turns it
// away (D189).
func TestHomeNeeds(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, csrf := ta.withActivity()
	ctx := context.Background()
	hx := []string{"HX-Request", "true"}
	src := ta.sourceID("main")
	if err := ta.st.SetRefreshResult(ctx, src, ta.clock.Add(-2*time.Hour), "the server answered 403 Forbidden"); err != nil {
		t.Fatal(err)
	}
	body := ta.home(c)
	mustContain(t, "Home", body, `hx-trigger="every 15s"`, `<h1 id="needs-title">Two things need you</h1>`,
		"A TV app wants to join", `<span class="mac">00:1A:79:00:00:02</span>`, `action="/admin/devices/00:1A:79:00:00:02/approve"`,
		`action="/admin/devices/00:1A:79:00:00:02/block"`, `name="from" value="home"`,
		"The last read of main failed", "the server answered 403 Forbidden. TVs still see the channels from the read before.",
		`href="/admin/sources#source-1"`,
		"Read at 08:00, brings 4 channels", "2 of 1 stream in use", "Its last read failed")
	mustNotContain(t, "Home with one account", body, "<select")

	// Let in, for another account.
	kids, err := ta.st.AddAccount(ctx, "Children")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "Home with two accounts", ta.home(c), fmt.Sprintf(`<option value="%d">Children</option>`, kids.ID))
	form := url.Values{"csrf": {csrf}, "from": {"home"}, "account": {fmt.Sprint(kids.ID)}}
	rec := ta.do("POST", "/admin/devices/00:1A:79:00:00:02/approve", form, c, hx...)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: status %d", rec.Code)
	}
	mustContain(t, "after letting it in", rec.Body.String(), `<div id="home"`, "Let 00:1A:79:00:00:02 in.", "One thing needs you")
	if d := ta.device("00:1A:79:00:00:02"); d.State != store.DeviceApproved || d.AccountID != kids.ID {
		t.Errorf("the device let in: %+v", d)
	}
	// Without htmx, the browser goes back to Home; a mistake shows there.
	rec = ta.do("POST", "/admin/devices/00:1A:79:00:00:02/block", url.Values{"csrf": {csrf}, "from": {"home"}}, c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/" {
		t.Errorf("turned away without htmx: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "from": {"home"}, "code": {"000000"}}, c, hx...)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="home"`) {
		t.Errorf("a wrong code: status %d", rec.Code)
	}

	// Locks without a PIN, and repair everywhere without ffmpeg.
	if err := ta.st.SetRefreshResult(ctx, src, ta.clock, ""); err != nil {
		t.Fatal(err)
	}
	body = ta.home(c)
	mustContain(t, "Home with nothing to do", body, "Nothing needs you", "nobody waits to join")
	ta.UseStreams(nil)
	if err := ta.st.SetRepairDefault(ctx, true); err != nil {
		t.Fatal(err)
	}
	lineup, _ := ta.lineupID(ctx)
	if err := ta.st.SetLineupGroupLocked(ctx, lineup, ta.groups(c)["News"].ID, true); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "Home", ta.home(c), "The lock does nothing yet", `href="/admin/settings/parental">Set a PIN</a>`,
		"Every channel is to be repaired, but there is no ffmpeg", "Nothing is playing, and nothing is about to be recorded.")
}

// Many devices that wait have a row each only for the first of them.
func TestHomeManyWait(t *testing.T) {
	ta := newTestAdmin(t)
	c, _ := ta.withLineup()
	for i := range 6 {
		if _, err := ta.st.SeeDevice(context.Background(), fmt.Sprintf("00:1A:79:00:00:%02d", 10+i), "MAG322", ta.clock.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	body := ta.home(c)
	mustContain(t, "Home", body, "Five things need you", "00:1A:79:00:00:15", "00:1A:79:00:00:12", "Two more devices want to join", `href="/admin/devices/new"`)
	mustNotContain(t, "Home", body, "00:1A:79:00:00:11", "00:1A:79:00:00:10")
}

func TestHomeWithoutSources(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, _ := ta.signIn("correct horse")
	body := ta.home(c)
	mustContain(t, "an empty Home", body, "One thing needs you", "<strong>Add a source</strong>", `class="button primary" href="/admin/sources#add-source"`)
	mustNotContain(t, "an empty Home", body, "Where it comes from")
}

// The channels that do not start are named while they are few, and hidden
// until they play again from Home, whatever playlist they are in (D138).
func TestHomeFailing(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	chans, _ := ta.channels(c, "")
	fail := func(name string) {
		t.Helper()
		if err := ta.st.NoteStreamFailed(ctx, chans[name].ChannelID, ta.clock.Add(-5*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ta.st.NoteStreamPlayed(ctx, chans["Alpha"].ChannelID, ta.clock.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	fail("Alpha")
	path := fmt.Sprintf("/admin/lineup/channels/%d/health", chans["Alpha"].ID)
	back := fmt.Sprintf("lineup=%d", store.DefaultLineupID)
	mustContain(t, "one that fails", ta.home(c), "One thing needs you", "Alpha does not start", "Its stream failed to start 5 minutes ago. Last played 3 hours ago.",
		`show=failing">Look at it</a>`, `action="`+path+`"`, `name="back" value="`+back+`"`)
	form := url.Values{"csrf": {csrf}, "from": {"home"}, "held": {"1"}, "back": {back}}
	mustContain(t, "hidden", ta.do("POST", path, form, c, hx...).Body.String(), `<div id="home"`, "Hid Alpha until it plays again.", "Nothing needs you")

	for _, name := range []string{"Alpha", "Bravo", "Charlie", "Delta"} {
		fail(name)
	}
	mustContain(t, "three that fail", ta.home(c), "Three channels do not start", "Bravo, Charlie and Delta.", `action="/admin/lineup/failing"`)
	mustContain(t, "all hidden", ta.do("POST", "/admin/lineup/failing", form, c, hx...).Body.String(), `<div id="home"`, "Hid 3 channels until they play again.", "Nothing needs you")
	if rec := ta.do("POST", "/admin/lineup/failing", form, c); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/" {
		t.Errorf("without htmx: %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
}

// Channels without a guide are named only while a guide has a likely match,
// which is worked out again once their number changes, or after a while.
func TestHomeGuides(t *testing.T) {
	ta := newTestAdmin(t)
	c, _, f, chans, _ := ta.withChoices()
	mustContain(t, "Home", ta.home(c), "Two channels have no guide", "One of them has a likely match in a guide that you have.", `show=no_guide">Look at the matches</a>`)
	f.suggest = nil
	mustContain(t, "Home again", ta.home(c), "Two channels have no guide")
	ta.clock = ta.clock.Add(guideHintFor + time.Minute)
	mustNotContain(t, "Home later", ta.home(c), "have no guide")

	// A choice made by hand, or a channel hidden, has them looked at again.
	f.suggest = map[int64][]guide.Option{chans["Delta"]: f.options}
	if err := ta.st.SetGuideChoice(context.Background(), store.GuideChoice{ChannelID: chans["Charlie"]}, ta.clock); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "Home with one left", ta.home(c), "Delta has no guide", "It has a likely match in a guide that you have.")
}

// What plays stands along the hours: a channel's programmes, a film as far
// as its box says, and a past programme; and what is known of its stream.
func TestHomeOnNow(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _, _, _, _ := ta.withChoices()
	ctx := context.Background()
	d, err := ta.st.ApproveDevice(ctx, "00:1A:79:00:00:01", 1, "Living room")
	if err != nil {
		t.Fatal(err)
	}
	alpha := entryOf(t, ta, c, "Alpha")
	charlie := entryOf(t, ta, c, "Charlie")
	src := ta.sourceID("main")
	ta.UseStreams(fakeStreams{
		{ID: "a", Kind: hub.PlaysChannel, DeviceID: d.ID, AccountID: 1, EntryID: alpha, SourceID: src, Source: "main", Channel: "Alpha", Started: ta.clock.Add(-3 * time.Minute),
			Bytes: 3 << 20, Playing: true, Repaired: true, Details: "1080i H.264, AC-3", Shared: true, HLS: true, Timeshift: true},
		{ID: "b", Kind: hub.PlaysChannel, DeviceID: 999, EntryID: charlie, SourceID: src, Source: "main", Channel: "Charlie", Started: ta.clock.Add(-65 * time.Minute)},
		{ID: "c", Kind: hub.PlaysChannel, DeviceID: d.ID, EntryID: alpha, SourceID: src, Source: "main", Channel: "Alpha", Started: ta.clock.Add(-2 * time.Minute),
			Playing: true, Transcoded: true, TranscodedBy: hub.TranscodedByOverscan, Profile: "h264-720p", Speed: 0.8, Behind: true, Graphics: true, Cut: true},
		{ID: "d", Kind: hub.PlaysArchive, DeviceID: d.ID, EntryID: alpha, SourceID: src, Source: "main", Channel: "Alpha", Started: ta.clock.Add(-10 * time.Minute),
			Playing: true, Programme: "Alpha Morning", Aired: ta.clock.Add(-30 * time.Minute)},
		{ID: "e", Kind: hub.PlaysChannel, DeviceID: d.ID, EntryID: 9999, SourceID: src, Source: "own", Channel: "Evening Films", Own: true, Programme: "Night Train",
			Started: ta.clock.Add(-20 * time.Minute), Playing: true},
	})
	body := ta.home(c)
	mustContain(t, "Home", body,
		// The hours start at 09:00, since it is 10:00.
		`<span class="at-0">09:00</span>`, `<span class="at-6">09:30</span>`, `<b class="at-12">10:00</b>`, `<span class="at-18">10:30</span>`,
		// The channel and its programmes.
		"<strong>Living room</strong>", `<span class="num">1</span> Alpha`, "From main, repaired",
		`class="show at-6 for-12 on" title="Alpha Morning, until 10:30"`, `class="show at-18 for-12" title="Alpha Noon, 10:30"`,
		`Alpha Morning <span>until 10:30</span>`, `<progress class="on-part" max="100" value="50"`,
		"<li>1080i H.264, AC-3</li>", "Repaired: this server rebuilds its timestamps", "Its source sends it as HLS", "shares one connection",
		"through a buffer", "Started 3 minutes ago, 3.0 MB sent",
		// One without a guide, of a device that is gone.
		"<strong>A removed device</strong>", "Waiting for the player to come back", "Nothing in its guide", `at-0 for-12 on before open" title="Nothing in its guide, since 08:55"`,
		// One that falls behind.
		"It is converted too slowly, and stutters", "Converted with h264-720p on this server&#39;s graphics, at 0.80x the speed it plays at", "would help", "which this server cuts",
		// A past programme, an hour long, which began to play ten minutes ago.
		"From main&#39;s archive, on Today at 09:30", `class="show at-10 for-12 on" title="Alpha Morning, 50 min left"`,
		// A channel of the household's own.
		"Made here", "Night Train", "5 of 1 stream in use")
	if n := strings.Count(body, `<i class="now at-12">`); n != 5 {
		t.Errorf("%d rows with the clock's line", n)
	}
}

// A film shows how much of it is left, from how far its box last said that
// it was; or since when it plays, if nobody knows how long it is.
func TestHomeFilm(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _ := ta.withLibrary()
	ctx := context.Background()
	d, err := ta.st.ApproveDevice(ctx, "00:1A:79:00:00:01", 1, "Living room")
	if err != nil {
		t.Fatal(err)
	}
	shelf := ta.shelfIDs(store.KindMovie)["Drama"]
	var film int64
	if err := ta.st.EachTitle(ctx, store.KindMovie, shelf, false, store.Sources{}, func(l store.TitleListing) error {
		if l.Name == "The Long Field" {
			film = l.ID
		}
		return nil
	}); err != nil || film == 0 {
		t.Fatalf("the film: %d, %v", film, err)
	}
	ta.UseStreams(fakeStreams{{ID: "f", Kind: hub.PlaysMovie, DeviceID: d.ID, ItemID: film, SourceID: ta.sourceID("films"), Source: "films", Channel: "The Long Field",
		Started: ta.clock.Add(-30 * time.Minute), Playing: true, Converted: true}})
	mustContain(t, "a film whose length is not known", ta.home(c), "Film, from films, converted", `title="The Long Field, since 09:30"`, "This server converts what the box cannot play")
	// It was 40 minutes in, five minutes ago, of 100.
	if err := ta.st.SetProgress(ctx, d.ProfileID, store.Progress{TitleID: film, Position: 2400, Duration: 6000, WatchedAt: ta.clock.Add(-5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a film under way", ta.home(c), `title="The Long Field, 55 min left"`, `The Long Field <span>until 10:55</span>`, `value="45"`)
}

// Recordings under way and soon to come stand on the timeline, and are
// called off from Home; one that failed is named for a day.
func TestHomeRecordings(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	ctx := context.Background()
	ta.UseRecorder(&fakeRecorder{dir: t.TempDir()})
	if err := ta.st.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	d, err := ta.st.ApproveDevice(ctx, "00:1A:79:00:00:01", 1, "Living room")
	if err != nil {
		t.Fatal(err)
	}
	add := func(title string, start time.Time, length time.Duration, state, why string) store.Recording {
		t.Helper()
		r, err := ta.st.ScheduleRecording(ctx, store.Recording{AccountID: 1, DeviceID: d.ID, EntryID: 1, Channel: "Alpha", Title: title, Start: start, Stop: start.Add(length), CreatedAt: ta.clock})
		if err != nil {
			t.Fatal(err)
		}
		if state != "" {
			if err := ta.st.SetRecordingState(ctx, r.ID, state, "", "", 0, why); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	add("Harbour Lights", ta.clock.Add(-3*time.Hour), time.Hour, store.RecordingFailed, "its source would not play the channel")
	add("Long Ago", ta.clock.Add(-50*time.Hour), time.Hour, store.RecordingFailed, "its source would not play the channel")
	now := add("Morning Match", ta.clock.Add(-30*time.Minute), time.Hour, store.RecordingRecording, "")
	soon := add("Night Crossing", ta.clock.Add(time.Hour), time.Hour, "", "")
	add("Tomorrow's Match", ta.clock.Add(24*time.Hour), time.Hour, "", "")
	ta.UseStreams(fakeStreams{{ID: "r", Kind: hub.PlaysChannel, DeviceID: -now.ID, EntryID: 1, SourceID: ta.sourceID("main"), Source: "main", Channel: "Alpha", Started: ta.clock, Playing: true}})
	body := ta.home(c)
	mustContain(t, "Home", body, "The recording of Harbour Lights failed", "Today 07:00 on Alpha: its source would not play the channel.",
		"<strong>Recording</strong>", "For Living room", "Recording now", `class="show at-6 for-12 on" title="Morning Match, until 10:30"`, ">Stop</button>",
		"Starts in 60 minutes", `class="show at-24 for-12" title="Night Crossing, 11:00 to 12:00"`, "Night Crossing <span>from 11:00</span>", ">Call off</button>")
	mustNotContain(t, "Home", body, "Long Ago", "Tomorrow", "/admin/streams/r/stop")

	form := url.Values{"csrf": {h[1]}, "from": {"home"}}
	rec := ta.do("POST", fmt.Sprintf("/admin/recordings/%d/cancel", soon.ID), form, c, "HX-Request", "true")
	mustContain(t, "called off", rec.Body.String(), `<div id="home"`, "Called off Night Crossing.")
	rec = ta.do("POST", fmt.Sprintf("/admin/recordings/%d/cancel", soon.ID), form, c, "HX-Request", "true")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "It is no longer to come.") {
		t.Errorf("called off again: status %d", rec.Code)
	}
}

// Home says that a source's subscription ends two weeks before it does.
func TestSubscriptionEnds(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _ := ta.withLibrary()
	ctx := context.Background()
	src := ta.sourceID("films")
	set := func(a store.SourceAccount) string {
		t.Helper()
		if _, err := ta.st.SetSourceAccount(ctx, src, a); err != nil {
			t.Fatal(err)
		}
		return ta.home(c)
	}
	mustNotContain(t, "a month before", set(store.SourceAccount{Status: "Active", ExpiresAt: ta.clock.AddDate(0, 1, 0)}), "subscription")
	mustContain(t, "twelve days before", set(store.SourceAccount{Status: "Active", ExpiresAt: ta.clock.AddDate(0, 0, 12), MaxConnections: 4}),
		"films: the subscription ends in 12 days", "On 25 November 2026, as its server says. Its channels, films and series stop with it.",
		`<p class="bad">The subscription ends in 12 days</p>`, "0 of 4 streams in use")
	mustContain(t, "the day before", set(store.SourceAccount{Status: "Active", ExpiresAt: ta.clock.AddDate(0, 0, 1)}), "The subscription ends tomorrow")
	mustContain(t, "the day itself", set(store.SourceAccount{Status: "Active", ExpiresAt: ta.clock.Add(time.Hour)}), "The subscription ends today")
	mustContain(t, "after it", set(store.SourceAccount{Status: "Active", ExpiresAt: ta.clock.Add(-time.Hour)}), "films: the subscription has ended")
	mustContain(t, "expired", set(store.SourceAccount{Status: "Expired"}), "films: the subscription has ended")
	mustContain(t, "turned off", set(store.SourceAccount{Status: "Banned"}), "films: the server says that the subscription is banned")
	// A read that fails is said before an end to come, and after one that
	// has.
	if err := ta.st.SetRefreshResult(ctx, src, ta.clock, "the server answered 403 Forbidden"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "both", ta.home(c), "films: the server says")
	mustContain(t, "both", set(store.SourceAccount{Status: "Active", ExpiresAt: ta.clock.AddDate(0, 0, 2)}), "The last read of films failed", "The subscription ends in 2 days")
	if err := ta.st.SetSourceEnabled(ctx, src, false); err != nil {
		t.Fatal(err)
	}
	mustNotContain(t, "a source that is off", ta.home(c), "subscription")
}

func TestTimeline(t *testing.T) {
	inZone(t, "UTC")
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, time.UTC) }
	line := newTimeline(at(19, 57), at(20, 42), 7)
	if !line.Start.Equal(at(19, 30)) || !line.End().Equal(at(23, 0)) || line.NowAt() != 14 {
		t.Errorf("from %v to %v, now at %d", line.Start, line.End(), line.NowAt())
	}
	if got, want := line.Marks(), []mark{{0, "19:30"}, {6, "20:00"}, {18, "21:00"}, {24, "21:30"}, {30, "22:00"}, {36, "22:30"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("marks %v, want %v", got, want)
	}
	for _, tc := range []struct {
		start, stop time.Time
		want        show
		ok          bool
	}{
		{at(20, 30), at(21, 0), show{At: 12, For: 6, When: "until 21:00", On: true}, true},
		{at(19, 0), at(20, 2), show{At: 0, For: 6, When: "until 20:02", Before: true}, true},
		{at(21, 0), at(23, 30), show{At: 18, For: 24, When: "21:00", After: true}, true},
		{at(18, 0), at(19, 0), show{}, false},
		{at(23, 0), at(23, 30), show{}, false},
		{at(21, 0), at(21, 2), show{}, false},
	} {
		if got, ok := line.place(tc.start, tc.stop, ""); got != tc.want || ok != tc.ok {
			t.Errorf("%v to %v: %+v %v, want %+v %v", clockText(tc.start), clockText(tc.stop), got, ok, tc.want, tc.ok)
		}
	}
}
