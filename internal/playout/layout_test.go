// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

var noon = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

// list is a channel's list: a film of 30 minutes, an episode of 45, one
// whose length is not known, and a film of 20 minutes and a half second.
var list = []store.OwnItem{
	{TitleID: 1, Name: "Quiet Harbour", Length: 1800},
	{TitleID: 2, EpisodeID: 20, Name: "Coastline S1 E1", Length: 2700},
	{TitleID: 3, Name: "Old Reel"},
	{TitleID: 4, Name: "Long Field", Length: 1200.5},
}

// show writes programmes as "12:00 Quiet Harbour" lines.
func show(ps []store.OwnProgramme) string {
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "%s-%s %s #%d\n", p.Start.Format("15:04:05.0"), p.Stop.Format("15:04:05.0"), p.Name, p.Item)
	}
	return b.String()
}

func TestLayoutInOrder(t *testing.T) {
	got := show(Layout(list, nil, noon, noon.Add(3*time.Hour)))
	want := `12:00:00.0-12:30:00.0 Quiet Harbour #0
12:30:00.0-13:15:00.0 Coastline S1 E1 #1
13:15:00.0-13:35:00.5 Long Field #3
13:35:00.5-14:05:00.5 Quiet Harbour #0
14:05:00.5-14:50:00.5 Coastline S1 E1 #1
14:50:00.5-15:10:01.0 Long Field #3
`
	if got != want {
		t.Errorf("Layout() =\n%swant\n%s", got, want)
	}
}

func TestLayoutGoesOn(t *testing.T) {
	last := store.OwnProgramme{Start: noon, Stop: noon.Add(45 * time.Minute), TitleID: 2, EpisodeID: 20, Item: 1, Name: "Coastline S1 E1"}
	got := show(Layout(list, &last, noon.Add(time.Hour), noon.Add(90*time.Minute)))
	want := "12:45:00.0-13:05:00.5 Long Field #3\n13:05:00.5-13:35:00.5 Quiet Harbour #0\n"
	if got != want {
		t.Errorf("after the episode:\n%swant\n%s", got, want)
	}
	// The list changed: the episode is now further down.
	moved := append([]store.OwnItem{{TitleID: 9, Name: "New Film", Length: 600}}, list...)
	got = show(Layout(moved, &last, noon.Add(time.Hour), noon.Add(70*time.Minute)))
	if want := "12:45:00.0-13:05:00.5 Long Field #4\n13:05:00.5-13:15:00.5 New Film #0\n"; got != want {
		t.Errorf("after the episode moved:\n%swant\n%s", got, want)
	}
	// The episode left the list: what took its place follows.
	gone := []store.OwnItem{list[0], list[3]}
	got = show(Layout(gone, &last, noon.Add(time.Hour), noon.Add(70*time.Minute)))
	if want := "12:45:00.0-13:05:00.5 Long Field #1\n13:05:00.5-13:35:00.5 Quiet Harbour #0\n"; got != want {
		t.Errorf("after the episode left:\n%swant\n%s", got, want)
	}
}

func TestLayoutWithNothingToPlay(t *testing.T) {
	if got := Layout(nil, nil, noon, noon.Add(time.Hour)); got != nil {
		t.Errorf("an empty list: %v", got)
	}
	if got := Layout([]store.OwnItem{list[2]}, nil, noon, noon.Add(time.Hour)); got != nil {
		t.Errorf("a list of unknown lengths: %v", got)
	}
}

// TestLayoutCatchesUp lays out a channel whose last programme ended ten
// days ago, as after the server was off: what is on now is what would be on
// had every programme since been laid out, and little of the past is kept.
func TestLayoutCatchesUp(t *testing.T) {
	last := store.OwnProgramme{Start: noon.Add(-30 * time.Minute), Stop: noon, TitleID: 1, Item: 0, Name: "Quiet Harbour"}
	now := noon.Add(10*24*time.Hour + 17*time.Minute)
	got := Layout(list, &last, now, now.Add(time.Hour))
	var full []store.OwnProgramme
	for at := last; at.Stop.Before(now.Add(time.Hour)); {
		more := Layout(list, &at, at.Stop, at.Stop.Add(time.Hour))
		full = append(full, more...)
		at = more[len(more)-1]
	}
	onAt := func(ps []store.OwnProgramme) store.OwnProgramme {
		for _, p := range ps {
			if !p.Start.After(now) && p.Stop.After(now) {
				return p
			}
		}
		t.Fatal("nothing on now")
		return store.OwnProgramme{}
	}
	if a, b := onAt(got), onAt(full); a != b {
		t.Errorf("on now %+v, want %+v", a, b)
	}
	if first := got[0]; first.Stop.Before(now.Add(-keepPast)) {
		t.Errorf("kept a programme that ended at %v", first.Stop)
	}
	if len(got) > 60 {
		t.Errorf("laid out %d programmes", len(got))
	}
	for i := 1; i < len(got); i++ {
		if !got[i].Start.Equal(got[i-1].Stop) {
			t.Fatalf("programme %d starts at %v, after one that ends at %v", i, got[i].Start, got[i-1].Stop)
		}
	}
}
