// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// guideHour is a programme of a test: its channel, when it starts and ends,
// in minutes from the test's clock, and its title.
type guideHour struct {
	channel     string
	start, stop int
	title       string
}

// withProgrammes gives the source main a guide.
func (ta *testAdmin) withProgrammes(hours ...guideHour) {
	ta.t.Helper()
	ctx := context.Background()
	src := ta.sourceID("main")
	channels, err := ta.st.GuideChannels(ctx, src)
	if err != nil {
		ta.t.Fatal(err)
	}
	w, err := ta.st.BeginGuide(ctx, src)
	if err != nil {
		ta.t.Fatal(err)
	}
	for _, gc := range channels {
		for _, h := range hours {
			if h.channel != gc.Name {
				continue
			}
			p := store.GuideProgramme{ChannelID: gc.ID, Start: ta.clock.Add(time.Duration(h.start) * time.Minute),
				Stop: ta.clock.Add(time.Duration(h.stop) * time.Minute), Title: h.title, Description: "About " + h.title + "."}
			if err := w.Add(ctx, p); err != nil {
				ta.t.Fatal(err)
			}
		}
	}
	if err := w.Commit(ctx, ta.clock, fmt.Sprint(hours)); err != nil {
		ta.t.Fatal(err)
	}
}

// entryIDs returns the entries of the household's lineup by their names.
func (ta *testAdmin) entryIDs() map[string]int64 {
	ta.t.Helper()
	entries, _, err := ta.st.LineupEntries(context.Background(), store.DefaultLineupID, store.EntryQuery{})
	if err != nil {
		ta.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, e := range entries {
		out[e.Name] = e.ID
	}
	return out
}

// tvAt is the address of the guide with a programme open.
func (ta *testAdmin) tvAt(entry int64, minutes int) (query string) {
	return url.Values{"entry": {itoa(entry)}, "start": {ta.clock.Add(time.Duration(minutes) * time.Minute).UTC().Format(guideTime)}}.Encode()
}

// TestTVGuide shows a playlist's channels with their programmes along the
// hours, and moves among the hours, the days and the categories (D193).
func TestTVGuide(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _ := ta.withLineup()
	ta.clock = time.Date(2026, 11, 13, 20, 42, 0, 0, time.UTC)
	ta.withProgrammes(guideHour{"Alpha", -102, -12, "Quiz of the Isles"}, guideHour{"Alpha", -12, 18, "Newsline"}, guideHour{"Alpha", 8, 78, "Harbour Tonight"},
		guideHour{"Bravo", 18, 200, "League Night"}, guideHour{"Bravo", 2 * 24 * 60, 2*24*60 + 60, "Bowls"}, guideHour{"Charlie", 600, 660, "Breakfast"})
	ids := ta.entryIDs()
	if err := ta.st.SetEntriesVisibility(context.Background(), store.DefaultLineupID, []int64{ids["Charlie"]}, store.Shown); err != nil {
		t.Fatal(err)
	}

	page := ta.do("GET", "/admin/lineup/guide", nil, c).Body.String()
	alpha := ta.tvAt(ids["Alpha"], -12)
	mustContain(t, "the guide", page, "<title>TV guide · Channels – Overscan</title>", `<h1 id="channels-title">All channels</h1>`,
		`<a href="/admin/lineup/guide" aria-current="page">TV guide</a>`, `<a href="/admin/lineup">List</a>`,
		`<a href="/admin/lineup/guide" aria-current="page">All channels<span class="aside">4</span></a>`, "Today, 19:30 to 23:00",
		`<span class="at-0">19:30</span>`, `<b class="at-14">20:42</b>`,
		`class="show at-0 for-12 before ended"`, ">Quiz of the Isles</span><small>until 20:30</small>",
		`class="show at-12 for-6 on" href="/admin/lineup/guide?`+strings.ReplaceAll(alpha, "&", "&amp;")+`"`, ">Newsline</span>",
		// It overlaps the one before, and starts where that one ends.
		`class="show at-18 for-12"`, ">Harbour Tonight</span>", `class="show at-18 for-24 after"`,
		"Nothing in the guide for this channel.", `>Find its guide</a>`, "Nothing in the guide at these hours.",
		`<a href="/admin/lineup/guide" aria-current="page">Today</a>`, ">Sat 14</a>", ">Sun 15</a>")
	mustNotContain(t, "the guide", page, ">Mon 16</a>", "Breakfast", "Previous")
	if n := strings.Count(page, "Nothing in the guide for this channel."); n != 1 {
		t.Errorf("%d channels with nothing in the guide, want Delta alone", n)
	}

	// Later, another day, and a category.
	later := url.Values{"at": {"2026-11-13T23:42:00Z"}}.Encode()
	mustContain(t, "the guide", page, `href="/admin/lineup/guide?`+later+`" aria-label="Later"`)
	page = ta.do("GET", "/admin/lineup/guide?"+later, nil, c).Body.String()
	mustContain(t, "later", page, "Tonight, 22:30 to 02:00", "League Night", `<span class="at-18">00:00</span>`)
	mustNotContain(t, "later", page, `<b class="at-`, "data-poll", `<i class="now`)
	page = ta.do("GET", "/admin/lineup/guide?at=2026-11-15T20:42:00Z", nil, c).Body.String()
	mustContain(t, "in two days", page, "Sunday, 19:30 to 23:00", "Bowls", ` aria-current="page">Sun 15</a>`)
	mustContain(t, "a time too far", ta.do("GET", "/admin/lineup/guide?at=2031-11-15T20:42:00Z", nil, c).Body.String(), "Today, 19:30 to 23:00")
	var sports int64
	groups, err := ta.st.LineupGroups(context.Background(), store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.Name == "Sports" {
			sports = g.ID
		}
	}
	page = ta.do("GET", fmt.Sprintf("/admin/lineup/guide?group=%d", sports), nil, c).Body.String()
	mustContain(t, "a category", page, `<h1 id="channels-title">Sports</h1>`, "<title>Sports · TV guide · Channels – Overscan</title>", "League Night",
		fmt.Sprintf(`<a href="/admin/lineup?group=%d">List</a>`, sports))
	mustNotContain(t, "a category", page, "Newsline")

	// What is open of a programme, by itself and in the page.
	for path, header := range map[string][]string{"/admin/lineup/guide/programme?" + alpha: {"HX-Request", "true"}, "/admin/lineup/guide?" + alpha: nil} {
		mustContain(t, path, ta.do("GET", path, nil, c, header...).Body.String(), `<h2 id="programme-title">Newsline</h2>`,
			"20:30 to 21:00, 30 min, on ", ">1 Alpha</a>", "About Newsline.", "This server cannot record.")
	}
	mustContain(t, "in the page", ta.do("GET", "/admin/lineup/guide?"+alpha, nil, c).Body.String(), `for-6 on picked"`)
	gone := ta.tvAt(ids["Alpha"], -11)
	mustContain(t, "one that went", ta.do("GET", "/admin/lineup/guide?"+gone, nil, c).Body.String(), "That programme is no longer in the guide.")
	if rec := ta.do("GET", "/admin/lineup/guide/programme?"+gone, nil, c, "HX-Request", "true"); rec.Code != http.StatusNotFound {
		t.Errorf("one that went: status %d", rec.Code)
	}
}

// TestTVGuideRecords records a programme from the guide, for whoever can
// have it, and calls it off (D193).
func TestTVGuideRecords(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf, ctx := h[1], context.Background()
	hx := []string{"HX-Request", "true"}
	ta.withProgrammes(guideHour{"Alpha", -60, -10, "Morning"}, guideHour{"Alpha", -10, 50, "Noon"}, guideHour{"Alpha", 50, 110, "Evening"})
	alpha := ta.entryIDs()["Alpha"]
	evening, noon := ta.tvAt(alpha, 50), ta.tvAt(alpha, -10)
	recorder := &fakeRecorder{dir: t.TempDir()}
	ta.UseRecorder(recorder)

	mustContain(t, "while recording is off", ta.do("GET", "/admin/lineup/guide?"+evening, nil, c).Body.String(), "Recording is off.",
		`<a href="/admin/recordings">Give recordings some room</a>`)
	rec := ta.do("POST", "/admin/lineup/guide/record", lineupForm(csrf, evening), c, hx...)
	if rec.Code != http.StatusConflict {
		t.Errorf("while recording is off: status %d", rec.Code)
	}
	mustContain(t, "while recording is off", rec.Body.String(), "Recording is off: give recordings room first.")
	if err := ta.st.SetRecordingsCap(ctx, 50); err != nil {
		t.Fatal(err)
	}

	// The household alone needs no choice of who it is for.
	page := ta.do("GET", "/admin/lineup/guide?"+evening, nil, c).Body.String()
	mustContain(t, "to record", page, ">Record</button>", `<option value="">Just this one</option><option value="weekly">Every `, `<option value="series">The whole series</option>`)
	mustNotContain(t, "to record", page, `name="account"`, "Will be recorded")
	page = ta.do("POST", "/admin/lineup/guide/record", lineupForm(csrf, evening), c, hx...).Body.String()
	mustContain(t, "recorded", page, "Will be recorded, for Household.", ">Call it off</button>", `<i class="rec-dot" title="Will be recorded">`)
	list, err := ta.st.Recordings(ctx, 0)
	if err != nil || len(list) != 1 || list[0].Title != "Evening" || list[0].AccountID != householdAccount || list[0].State != store.RecordingScheduled ||
		recorder.woken != 0 {
		t.Fatalf("recordings %+v, woken %d, %v", list, recorder.woken, err)
	}
	rec = ta.do("POST", "/admin/lineup/guide/calloff", lineupForm(csrf, evening, "recording", itoa(list[0].ID)), c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/lineup/guide?"+evening {
		t.Errorf("without htmx: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	page = ta.do("GET", "/admin/lineup/guide?"+evening, nil, c).Body.String()
	mustContain(t, "called off", page, `<option value="">Just this one</option>`)
	mustNotContain(t, "called off", page, "rec-dot")

	// Somebody else has the playlist too, and somebody has none of the
	// channel's sources.
	upstairs, err := ta.st.AddAccount(ctx, "Upstairs")
	if err != nil {
		t.Fatal(err)
	}
	away, err := ta.st.AddAccount(ctx, "Away")
	if err != nil {
		t.Fatal(err)
	}
	two, err := ta.st.AddSource(ctx, source.Settings{Name: "two", URL: "http://provider.example/two.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.st.SetAccountSources(ctx, away.ID, store.Sources{Only: true, IDs: []int64{two}}); err != nil {
		t.Fatal(err)
	}
	page = ta.do("GET", "/admin/lineup/guide?"+noon, nil, c).Body.String()
	mustContain(t, "one on now", page, `<option value="">The rest of it</option>`, `<option value="1">Household</option><option value="`+itoa(upstairs.ID)+`">Upstairs</option>`)
	mustNotContain(t, "one on now", page, ">Away</option>")
	page = ta.do("POST", "/admin/lineup/guide/record", lineupForm(csrf, noon, "account", itoa(upstairs.ID)), c, hx...).Body.String()
	mustContain(t, "for somebody", page, "Will be recorded, for Upstairs.")
	if recorder.woken != 1 {
		t.Errorf("the recorder was woken %d times", recorder.woken)
	}
	list, _ = ta.st.Recordings(ctx, 0, store.RecordingScheduled)
	if len(list) != 1 || list[0].AccountID != upstairs.ID {
		t.Fatalf("recordings %+v", list)
	}
	if err := ta.st.SetRecordingState(ctx, list[0].ID, store.RecordingRecording, "", "Noon.ts", 0, ""); err != nil {
		t.Fatal(err)
	}
	page = ta.do("GET", "/admin/lineup/guide?"+noon, nil, c).Body.String()
	mustContain(t, "under way", page, "Being recorded, for Upstairs.", ">Stop recording</button>", `hx-confirm="Stop recording Noon?`)
	if err := ta.st.SetRecordingState(ctx, list[0].ID, store.RecordingFailed, "", "Noon.ts", 188, "the recordings folder is full"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "cut short", ta.do("GET", "/admin/lineup/guide?"+noon, nil, c).Body.String(), "Recorded in part: the recordings folder is full.",
		`<option value="">The rest of it</option>`)

	for what, form := range map[string]url.Values{"for one who cannot": lineupForm(csrf, evening, "account", itoa(away.ID)),
		"for nobody": lineupForm(csrf, evening, "account", "x"), "one that ended": lineupForm(csrf, ta.tvAt(alpha, -60))} {
		if rec := ta.do("POST", "/admin/lineup/guide/record", form, c, hx...); rec.Code != http.StatusConflict {
			t.Errorf("%s: status %d", what, rec.Code)
		}
	}
	if rec := ta.do("POST", "/admin/lineup/guide/lose", lineupForm(csrf, evening), c, hx...); rec.Code != http.StatusNotFound {
		t.Errorf("no such action: status %d", rec.Code)
	}

	// In a playlist of its own, for the person who has it, and in the API.
	copied, err := ta.st.CopyLineup(ctx, store.DefaultLineupID, "Upstairs")
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.st.SetAccountLineup(ctx, upstairs.ID, copied); err != nil {
		t.Fatal(err)
	}
	entries, _, err := ta.st.LineupEntries(ctx, copied, store.EntryQuery{Text: "Alpha"})
	if err != nil || len(entries) != 1 {
		t.Fatalf("the copy's entries %+v, %v", entries, err)
	}
	theirs := "lineup=" + itoa(copied) + "&" + ta.tvAt(entries[0].ID, 50)
	page = ta.do("POST", "/admin/lineup/guide/record", lineupForm(csrf, theirs), c, hx...).Body.String()
	mustContain(t, "in another playlist", page, "Will be recorded, for Upstairs.")
	body := func(entry, account int64) string {
		return fmt.Sprintf(`{"entry_id": %d, "start": %q, "account_id": %d}`, entry, ta.clock.Add(50*time.Minute).Format(time.RFC3339), account)
	}
	apiErrorOf(t, ta.apiDo("POST", "recordings", body(entries[0].ID, 0), c, h...), http.StatusNotFound, "not_found")
	apiErrorOf(t, ta.apiDo("POST", "recordings?lineup="+itoa(copied), body(entries[0].ID, householdAccount), c, h...), http.StatusConflict, "no_account")
	var booked apiRecording
	got := ta.apiDo("POST", "recordings?lineup="+itoa(copied), body(entries[0].ID, upstairs.ID), c, h...)
	if err := json.Unmarshal(got.Body.Bytes(), &booked); err != nil || got.Code != http.StatusOK || booked.Title != "Evening" || booked.Account != upstairs.ID {
		t.Errorf("in the API: status %d, %s", got.Code, got.Body)
	}
}

// TestTVGuideRepeats records a programme every week and a whole series from
// the guide, shows them on the Recordings page, and stops them there, in the
// guide and in the API (D194).
func TestTVGuideRepeats(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf, ctx := h[1], context.Background()
	hx := []string{"HX-Request", "true"}
	ta.clock = time.Date(2026, 11, 13, 18, 0, 0, 0, time.UTC) // a Friday
	const day, week = 24 * 60, 7 * 24 * 60
	ta.withProgrammes(guideHour{"Alpha", -60, -10, "Newsline"}, guideHour{"Alpha", -10, 50, "Rowing"}, guideHour{"Alpha", 120, 180, "Newsline"},
		guideHour{"Alpha", day, day + 60, "Rowing"}, guideHour{"Alpha", week - 10, week + 50, "Rowing (New)"}, guideHour{"Alpha", week + 120, week + 180, "Newsline"},
		guideHour{"Bravo", 120, 180, "Bowls"})
	ids := ta.entryIDs()
	alpha := ids["Alpha"]
	ta.UseRecorder(&fakeRecorder{dir: t.TempDir(), st: ta.st})
	ended, rowing, tonight, bowls := ta.tvAt(alpha, -60), ta.tvAt(alpha, -10), ta.tvAt(alpha, 120), ta.tvAt(ids["Bravo"], 120)
	record := func(back, kind string) string {
		t.Helper()
		return ta.do("POST", "/admin/lineup/guide/record", lineupForm(csrf, back, "repeat", kind), c, hx...).Body.String()
	}
	toCome := func(want ...string) []store.Recording {
		t.Helper()
		recs, err := ta.st.Recordings(ctx, 0, store.RecordingScheduled)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, rec := range recs {
			got = append(got, rec.Start.UTC().Format("Mon 2 15:04 ")+rec.Title)
		}
		if !slices.Equal(got, want) {
			t.Errorf("to come: %q, not %q", got, want)
		}
		return recs
	}
	mustContain(t, "while recording is off", record(rowing, "series"), "Recording is off: give recordings room first.")
	if err := ta.st.SetRecordingsCap(ctx, 50); err != nil {
		t.Fatal(err)
	}

	// The one on now begins a series, which is counted in the guide.
	page := ta.do("GET", "/admin/lineup/guide?"+rowing, nil, c).Body.String()
	mustContain(t, "one on now", page, `<option value="weekly">Every Friday</option>`, `<option value="series">The whole series (2 in the guide)</option>`)
	page = record(rowing, "series")
	mustContain(t, "a series", page, "Will be recorded, for Household.", "The whole series is recorded, for Household.", ">Call this one off</button>",
		">Stop the series</button>")
	mustNotContain(t, "a series", page, `name="account"`, "record-repeat")
	recs := toCome("Fri 13 17:50 Rowing", "Sat 14 18:00 Rowing", "Fri 20 17:50 Rowing (New)")

	// One that has ended begins what is to come of it every week: the one of
	// that hour is an hour and more away tonight.
	page = ta.do("GET", "/admin/lineup/guide?"+ended, nil, c).Body.String()
	mustContain(t, "one that ended", page, `<select id="record-repeat" name="repeat"><option value="weekly">Every Friday</option>`)
	page = record(tonight, "weekly")
	mustContain(t, "every week", page, "Recorded every Friday, for Household.", ">Stop every week</button>")
	recs = toCome("Fri 13 17:50 Rowing", "Fri 13 20:00 Newsline", "Sat 14 18:00 Rowing", "Fri 20 17:50 Rowing (New)", "Fri 20 20:00 Newsline")
	mustNotContain(t, "one of another hour", ta.do("GET", "/admin/lineup/guide?"+ended, nil, c).Body.String(), "Recorded every Friday")

	// One of them can be called off by itself, and recorded after all.
	page = ta.do("POST", "/admin/lineup/guide/calloff", lineupForm(csrf, tonight, "recording", itoa(recs[1].ID)), c, hx...).Body.String()
	mustContain(t, "one called off", page, ">Record</button>", "Recorded every Friday, for Household.", ">Stop every week</button>")
	mustNotContain(t, "one called off", page, "Will be recorded, for", "record-repeat")
	toCome("Fri 13 17:50 Rowing", "Sat 14 18:00 Rowing", "Fri 20 17:50 Rowing (New)", "Fri 20 20:00 Newsline")
	mustContain(t, "after all", record(tonight, ""), "Will be recorded, for Household.")

	// One to be recorded by itself can become a series, and stays when that
	// is stopped.
	mustContain(t, "by itself", record(bowls, ""), "Will be recorded, for Household.", `<select id="record-repeat" name="repeat"><option value="weekly">`)
	mustContain(t, "and then a series", record(bowls, "series"), "The whole series is recorded, for Household.")

	page = ta.do("GET", "/admin/recordings", nil, c).Body.String()
	mustContain(t, "the page", page, "Every week and whole series", "Every Friday at about 20:00, from Alpha", "The whole series, from Alpha",
		"<td>Tonight at 20:00</td>", "and 1 more", "<td>Today at 17:50", "and 2 more", `<td class="muted">Household<div class="note">whole series</div></td>`)
	inOrder(t, "the page", page, ">Coming up<", ">Every week and whole series<", ">Recorded<")

	var listed struct {
		Upcoming []apiRecording `json:"upcoming"`
		Repeats  []apiRepeat    `json:"repeats"`
	}
	if err := json.Unmarshal(ta.apiDo("GET", "recordings", "", c, h...).Body.Bytes(), &listed); err != nil || len(listed.Repeats) != 3 {
		t.Fatalf("in the API: %+v, %v", listed, err)
	}
	news, series := listed.Repeats[1], listed.Repeats[2]
	if news.Title != "Newsline" || news.Kind != "weekly" || news.Weekday != "friday" || news.Time != "20:00" || news.Account != householdAccount ||
		series.Title != "Rowing" || series.Kind != "series" || series.Weekday != "" || listed.Upcoming[0].Repeat != series.ID {
		t.Errorf("in the API: %+v", listed)
	}

	// Stopping a series calls off what is to come of it.
	page = ta.do("POST", "/admin/recordings/repeats/"+itoa(series.ID)+"/stop", lineupForm(csrf, ""), c, hx...).Body.String()
	mustContain(t, "stopped", page, "The series Rowing is no longer recorded. The 3 to come are called off.")
	page = ta.do("POST", "/admin/lineup/guide/norepeat", lineupForm(csrf, bowls, "repeat", itoa(listed.Repeats[0].ID)), c, hx...).Body.String()
	mustContain(t, "stopped in the guide", page, "Will be recorded, for Household.", ">Call it off</button>")
	mustNotContain(t, "stopped in the guide", page, "The whole series is recorded")
	toCome("Fri 13 20:00 Newsline", "Fri 13 20:00 Bowls", "Fri 20 20:00 Newsline")
	if rec := ta.apiDo("DELETE", "recordings/repeats/"+itoa(news.ID), "", c, h...); rec.Code != http.StatusNoContent {
		t.Errorf("stopped in the API: status %d", rec.Code)
	}
	toCome("Fri 13 20:00 Newsline", "Fri 13 20:00 Bowls")
	apiErrorOf(t, ta.apiDo("DELETE", "recordings/repeats/"+itoa(news.ID), "", c, h...), http.StatusNotFound, "not_found")

	body := func(kind string) string {
		return fmt.Sprintf(`{"entry_id": %d, "start": %q, "repeat": %q}`, alpha, ta.clock.Add(120*time.Minute).Format(time.RFC3339), kind)
	}
	var added apiRepeat
	got := ta.apiDo("POST", "recordings/repeats", body("weekly"), c, h...)
	if err := json.Unmarshal(got.Body.Bytes(), &added); err != nil || got.Code != http.StatusOK || added.Title != "Newsline" || added.Channel != "Alpha" {
		t.Errorf("in the API: status %d, %s", got.Code, got.Body)
	}
	apiErrorOf(t, ta.apiDo("POST", "recordings/repeats", body("weekly"), c, h...), http.StatusConflict, "repeats")
	apiErrorOf(t, ta.apiDo("POST", "recordings/repeats", body("daily"), c, h...), http.StatusBadRequest, "bad_repeat")
}

// TestRecordingOf picks the recording of a programme among its channel's.
func TestRecordingOf(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, time.UTC) }
	p := store.Programme{Start: at(20, 0), Stop: at(21, 0)}
	for _, tc := range []struct {
		what string
		recs []store.Recording
		want int64
	}{
		{"none", nil, 0},
		{"its own", []store.Recording{{ID: 1, Start: at(20, 0), Stop: at(21, 0)}}, 1},
		{"the one before", []store.Recording{{ID: 1, Start: at(19, 0), Stop: at(20, 0)}}, 0},
		{"by time, over it", []store.Recording{{ID: 1, Start: at(19, 0), Stop: at(23, 0), Timed: true}}, 1},
		{"by time, over a little of it", []store.Recording{{ID: 1, Start: at(19, 0), Stop: at(20, 10), Timed: true}}, 0},
		{"its last minutes", []store.Recording{{ID: 1, Start: at(20, 50), Stop: at(21, 0)}}, 1},
		{"a part, then the rest", []store.Recording{{ID: 1, Start: at(20, 0), Stop: at(21, 0), State: store.RecordingFailed}, {ID: 2, Start: at(20, 40), Stop: at(21, 0)}}, 2},
		{"called off", []store.Recording{{ID: 1, Start: at(20, 0), Stop: at(21, 0), State: store.RecordingCancelled}}, 0},
	} {
		got := int64(0)
		if rec := recordingOf(p, tc.recs); rec != nil {
			got = rec.ID
		}
		if got != tc.want {
			t.Errorf("%s: %d, want %d", tc.what, got, tc.want)
		}
	}
	line := newTimeline(at(20, 0), at(20, 0), 2)
	shows := line.programmes([]store.Programme{{Start: at(20, 0), Stop: at(20, 30), Title: "a"}, {Start: at(20, 10), Stop: at(20, 25), Title: "b"},
		{Start: at(20, 20), Stop: at(20, 40), Title: "c"}})
	var got []string
	for _, s := range shows {
		got = append(got, fmt.Sprint(s.Title, s.At, "+", s.For))
	}
	if want := []string{"a0+6", "c6+2"}; !slices.Equal(got, want) {
		t.Errorf("programmes that overlap %q, want %q", got, want)
	}
}
