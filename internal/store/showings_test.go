// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"slices"
	"testing"
	"time"
)

func TestShowName(t *testing.T) {
	for _, same := range [][]string{
		{"The Long Field", "the long field", "The Long Field ᴺᴱᵂ", "The Long Field (New)", "New: The Long Field", "The Long Field S02 E05",
			"The Long Field S2E5 The Rocks", "The Long Field [HD]", "The Long Field: Season 2, Episode 5"},
		{"Miller's Yard", "Miller’s Yard", "Millers Yard"},
		{"École du soir", "Ecole du soir"},
		{"Live at Nine", "Live: Live at Nine", "Live at Nine ᴸᶦᵛᵉ"},
	} {
		for _, title := range same {
			if got, want := showName(title), showName(same[0]); got != want {
				t.Errorf("%q is %q, not %q", title, got, want)
			}
		}
	}
	for _, two := range [][2]string{{"Saturday Night Live", "Saturday Night"}, {"The New", "The"}, {"Rowing 2", "Rowing"}, {"S1 E2", "S1 E3"},
		{"!!!", "???"}, {"新闻", "体育"}, {"Room 4", "Room 5"}} {
		if showName(two[0]) == showName(two[1]) {
			t.Errorf("%q and %q are both %q", two[0], two[1], showName(two[0]))
		}
	}
}

func TestEpisodeOf(t *testing.T) {
	for _, c := range []struct {
		p    Programme
		want string
	}{
		{Programme{Title: "The Long Field S02 E05"}, "s2e5"},
		{Programme{Title: "The Long Field", SubTitle: "S2 Ep. 5: The Rocks"}, "s2e5"},
		{Programme{Title: "The Long Field", SubTitle: "The Rocks", Description: "Season 2, Episode 5. The tide turns."}, "s2e5"},
		{Programme{Title: "The Long Field", SubTitle: "The Rocks!"}, "name the rocks"},
		{Programme{Title: "The Long Field", Description: "The tide turns."}, ""},
		{Programme{Title: "The Long Field", SubTitle: " - "}, ""},
	} {
		if got := episodeOf(c.p); got != c.want {
			t.Errorf("%+v is episode %q, not %q", c.p, got, c.want)
		}
	}
}

// showingsAt lists showings as "Mon 21:00 episode".
func showingsAt(list []Showing, loc *time.Location) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.Start.In(loc).Format("Mon 15:04")+" "+s.Episode)
	}
	return out
}

func TestShowings(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	// A Monday, in the week that summer time ends in: on Sunday 25 October.
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 10, 18+day, hour, minute, 0, 0, london) }
	p := func(start time.Time, title, subtitle string) Programme {
		return Programme{Start: start.UTC(), Stop: start.Add(time.Hour).UTC(), Title: title, SubTitle: subtitle}
	}
	weekly := RecordingRepeat{Title: "Rowing", Kind: RepeatWeekly, Weekday: time.Monday, Minute: 21 * 60}
	series := RecordingRepeat{Title: "Rowing", Kind: RepeatSeries}
	for name, c := range map[string]struct {
		r     RecordingRepeat
		ps    []Programme
		known map[string]time.Time
		want  []string
	}{
		"weekly: its day and time, the nearest of two, over the change of the clocks": {r: weekly, ps: []Programme{
			p(at(1, 20, 30), "Rowing", ""), p(at(1, 21, 10), "Rowing", ""), p(at(2, 21, 0), "Rowing", ""), p(at(8, 21, 0), "Rowing ᴺᴱᵂ", "")},
			want: []string{"Mon 21:10 on 2026-10-19", "Mon 21:00 on 2026-10-26"}},
		"weekly: another show, and an hour off": {r: weekly, ps: []Programme{p(at(1, 21, 0), "Sailing", ""), p(at(1, 22, 0), "Rowing", ""),
			p(at(1, 20, 0), "Rowing", "")}},
		"weekly: taken that week": {r: weekly, ps: []Programme{p(at(1, 21, 10), "Rowing", ""), p(at(8, 21, 0), "Rowing", "")},
			known: map[string]time.Time{"on 2026-10-19": at(1, 21, 0)}, want: []string{"Mon 21:00 on 2026-10-26"}},
		"weekly: a little after midnight": {r: RecordingRepeat{Title: "Rowing", Kind: RepeatWeekly, Weekday: time.Monday, Minute: 23*60 + 45},
			ps: []Programme{p(at(2, 0, 20), "Rowing", "")}, want: []string{"Tue 00:20 on 2026-10-19"}},
		"series: each episode once": {r: series, ps: []Programme{p(at(1, 21, 0), "Rowing", "S1 E1"), p(at(2, 9, 0), "Rowing", "S1 E1"),
			p(at(2, 21, 0), "Rowing", "S1 E2"), p(at(3, 21, 0), "Sailing", "S1 E3"), p(at(4, 21, 0), "Rowing S1 E4", "")},
			known: map[string]time.Time{"s1e4": at(-7, 21, 0)}, want: []string{"Mon 21:00 s1e1", "Tue 21:00 s1e2"}},
		"series: subtitles": {r: series, ps: []Programme{p(at(1, 21, 0), "Rowing", "The heats"), p(at(2, 9, 0), "Rowing", "The heats"),
			p(at(2, 21, 0), "Rowing", "The final")}, want: []string{"Mon 21:00 name the heats", "Tue 21:00 name the final"}},
		"series: no episodes": {r: series, ps: []Programme{p(at(1, 21, 0), "Rowing", ""), p(at(1, 22, 0), "Rowing", "")},
			known: map[string]time.Time{"at 2026-10-19T20:00:00Z": at(1, 21, 0)}, want: []string{"Mon 22:00 at 2026-10-19T21:00:00Z"}},
		"series: a subtitle that says nothing": {r: series, ps: []Programme{p(at(1, 13, 0), "Rowing", "Results"), p(at(1, 21, 0), "Rowing", "Results"),
			p(at(2, 13, 5), "Rowing", "Results")}, want: []string{"Mon 13:00 at 2026-10-19T12:00:00Z", "Mon 21:00 at 2026-10-19T20:00:00Z",
			"Tue 13:05 at 2026-10-20T12:05:00Z"}},
		"series: a subtitle that said nothing before": {r: series, ps: []Programme{p(at(1, 13, 0), "Rowing", "Results"), p(at(2, 13, 0), "Rowing", "Results")},
			known: map[string]time.Time{"name results": at(1, 13, 0)}, want: []string{"Tue 13:00 at 2026-10-20T12:00:00Z"}},
		"what has begun, and what stands for no programme": {r: series, ps: []Programme{p(at(0, 21, 0), "Rowing", ""),
			{Start: at(1, 9, 0), Stop: at(1, 10, 0), Title: "Rowing", Placeholder: true}}},
	} {
		if got := showingsAt(c.r.Showings(c.ps, c.known, at(1, 0, 0), london), london); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, not %q", name, got, c.want)
		}
	}
}
