// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

// TestSourceChanges reads a source again and again, and checks what its last
// change was (D191): the first read is none, a read that finds what is there
// leaves it, and a channel or a title that comes back is new.
func TestSourceChanges(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	id := addSources(t, s, xtreamSource("one"))["one"]
	at := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)
	hour := func(n int) time.Time { return at.Add(time.Duration(n) * time.Hour) }

	for i, tc := range []struct {
		names []string
		want  ListChange
	}{
		{[]string{"Alpha", "Bravo"}, ListChange{}},
		{[]string{"Alpha", "Bravo"}, ListChange{}},
		{[]string{"Alpha", "Bravo", "Charlie"}, ListChange{At: hour(2), New: 1}},
		{[]string{"Alpha", "Bravo", "Charlie"}, ListChange{At: hour(2), New: 1}},
		{[]string{"Alpha"}, ListChange{At: hour(4), Gone: 2}},
		{[]string{"Alpha", "Bravo", "Delta"}, ListChange{At: hour(5), New: 2}},
	} {
		apply(t, s, id, hour(i), grouped(tc.names...))
		src, err := s.Source(ctx, id)
		if err != nil || src.Changed != tc.want {
			t.Errorf("read %d of the channels: %+v, %v, want %+v", i, src.Changed, err, tc.want)
		}
	}

	title := func(key string) LibraryTitle { return LibraryTitle{Key: key, Category: "21", Name: "Film " + key} }
	for i, tc := range []struct {
		titles []LibraryTitle
		want   ListChange
	}{
		{[]LibraryTitle{title("1"), title("2")}, ListChange{}},
		{[]LibraryTitle{title("1"), title("2"), title("1")}, ListChange{}},
		{[]LibraryTitle{title("1"), title("3"), title("4")}, ListChange{At: hour(2), New: 2, Gone: 1}},
		{[]LibraryTitle{title("1"), title("3"), title("4")}, ListChange{At: hour(2), New: 2, Gone: 1}},
		{[]LibraryTitle{title("1"), title("2"), title("3"), title("4")}, ListChange{At: hour(4), New: 1}},
	} {
		if _, err := s.ApplyLibrary(ctx, id, KindMovie, filmCategories, tc.titles, hour(i)); err != nil {
			t.Fatal(err)
		}
		reads, err := s.LibraryReads(ctx)
		if err != nil || len(reads) != 1 || reads[0].Changed != tc.want {
			t.Errorf("read %d of the films: %+v, %v, want %+v", i, reads, err, tc.want)
		}
	}
}

// TestSourceUse counts what a source does for the channels that devices see:
// once for a channel of two lineups, not for one that is hidden, and the
// channels of other sources that it backs (D109).
func TestSourceUse(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	ids := addSources(t, s, testSource("one", 1, NumbersPlaylist), testSource("two", 1, NumbersPlaylist))
	one := grouped("Alpha/News", "Bravo/News", "Charlie/News")
	one[0].Logo = "http://logos.example/alpha.png"
	apply(t, s, ids["one"], at, one)
	apply(t, s, ids["two"], at, grouped("Alpha HD/News", "Bravo HD/News"))
	alpha, hd := entryIn(t, s, DefaultLineupID, "Alpha"), entryIn(t, s, DefaultLineupID, "Alpha HD")
	if err := s.SetEntryBackups(ctx, DefaultLineupID, alpha.ID, []int64{hd.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CopyLineup(ctx, DefaultLineupID, "Upstairs"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]SourceUse{"one": {Plays: 3, Logos: 1}, "two": {Plays: 2, Backs: 1}} {
		if got, err := s.SourceUse(ctx, ids[name]); err != nil || got != want {
			t.Errorf("the use of %s: %+v, %v, want %+v", name, got, err, want)
		}
	}
	if _, err := s.db.Exec("UPDATE lineup_entries SET hidden = 1 WHERE channel_id = ?", alpha.ChannelID); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]SourceUse{"one": {Plays: 2, Logos: 1}, "two": {Plays: 2}} {
		if got, err := s.SourceUse(ctx, ids[name]); err != nil || got != want {
			t.Errorf("the use of %s with Alpha hidden: %+v, %v, want %+v", name, got, err, want)
		}
	}
}
