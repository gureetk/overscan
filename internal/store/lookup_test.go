// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// TestLookupTitles checks which titles of a source are looked up for their
// posters, and in which order (D183).
func TestLookupTitles(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	src := addSources(t, s, xtreamSource("main"))["main"]
	now := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	before := now.Add(-7 * 24 * time.Hour)
	old := now.AddDate(0, -6, 0)
	categories := []LibraryCategory{{Key: "a", Name: "Drama"}, {Key: "b", Name: "Comedy"}, {Key: "h", Name: "Hidden"}, {Key: "l", Name: "Locked"}}
	// Two shelves of more films than are looked up in one go, a new film
	// and some that are left out.
	var filmList []LibraryTitle
	for _, c := range []string{"a", "b"} {
		for i := range lookupStride + 2 {
			filmList = append(filmList, LibraryTitle{Key: fmt.Sprintf("%s%d", c, i), Name: fmt.Sprintf("Film %s%02d", c, i), Category: c,
				AddedAt: old.Add(-time.Duration(i) * time.Hour)})
		}
	}
	filmList = append(filmList,
		LibraryTitle{Key: "new", Name: "New film", Category: "b", AddedAt: now.Add(-24 * time.Hour)},
		LibraryTitle{Key: "poster", Name: "With a poster", Category: "a", AddedAt: now, Poster: "http://img.example/p.jpg"},
		LibraryTitle{Key: "broken", Name: "With one that does not load", AddedAt: old, Poster: "http://img.example/broken.jpg"},
		LibraryTitle{Key: "adult", Name: "For adults", Category: "a", AddedAt: now, Adult: true},
		LibraryTitle{Key: "hidden", Name: "On a hidden shelf", Category: "h", AddedAt: now},
		LibraryTitle{Key: "locked", Name: "On a locked shelf", Category: "l", AddedAt: now},
		LibraryTitle{Key: "hidden1", Name: "Hidden itself", Category: "a", AddedAt: now},
		LibraryTitle{Key: "locked1", Name: "Locked itself", Category: "a", AddedAt: now})
	seriesList := []LibraryTitle{
		{Key: "1", Name: "Old series", Category: "a", AddedAt: old},
		{Key: "2", Name: "Series with a new episode", Category: "a", AddedAt: now.Add(-13 * 24 * time.Hour)},
		{Key: "3", Name: "Series of last month", Category: "a", AddedAt: now.Add(-20 * 24 * time.Hour)},
	}
	for kind, titles := range map[string][]LibraryTitle{KindMovie: filmList, KindSeries: seriesList} {
		if _, err := s.ApplyLibrary(ctx, src, kind, categories, titles, now); err != nil {
			t.Fatal(err)
		}
	}
	ids := titleIDs(t, s)
	for key, set := range map[string]func(context.Context, string, string, bool) error{"Hidden": s.SetShelfHidden, "Locked": s.SetShelfLocked} {
		if err := set(ctx, KindMovie, "name:"+key, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetTitlesHidden(ctx, []int64{ids["Hidden itself"]}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTitlesLocked(ctx, []int64{ids["Locked itself"]}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.PictureFailed(ctx, src, "http://img.example/broken.jpg", now); err != nil {
		t.Fatal(err)
	}

	names := map[int64]string{}
	for name, id := range ids {
		names[id] = name
	}
	next := func(limit int) []string {
		t.Helper()
		got, err := s.LookupTitles(ctx, src, before, now, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, id := range got {
			out = append(out, names[id])
		}
		return out
	}
	// The new film; 20 of each shelf, whose places count the titles that
	// are not looked up; the films on none; the series; and then the rest.
	want := []string{"New film"}
	for i := range lookupStride - 1 { // after the one with a poster
		want = append(want, fmt.Sprintf("Film a%02d", i))
	}
	for i := range lookupStride - 1 { // after the new one
		want = append(want, fmt.Sprintf("Film b%02d", i))
	}
	want = append(want, "With one that does not load", "Series with a new episode", "Series of last month", "Old series",
		"Film a19", "Film a20", "Film a21", "Film b19", "Film b20", "Film b21")
	if got := next(1000); !slices.Equal(got, want) {
		t.Errorf("looked up\n%q, want\n%q", got, want)
	}
	if got := next(3); !slices.Equal(got, want[:3]) {
		t.Errorf("the first three: %q", got)
	}
	count := func(when string, want LookupCounts) {
		t.Helper()
		if got, err := s.LookupCounts(ctx, src, before); err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", when, got, err, want)
		}
	}
	count("at first", LookupCounts{Left: len(want)})

	// Asked about: one with a poster in its details, one without, and one
	// that failed. A device opened another.
	if err := s.SetMovieDetails(ctx, ids["New film"], TitleDetails{Poster: "http://img.example/new.jpg"}, "", now); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Film a00", "Film a03"} {
		if err := s.SetMovieDetails(ctx, ids[name], TitleDetails{}, "", now); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"New film", "Film a00", "Film a01"} {
		if err := s.SetLookedUp(ctx, ids[name], now); err != nil {
			t.Fatal(err)
		}
	}
	count("after three", LookupCounts{Asked: 3, Found: 1, Left: len(want) - 4})
	if got := next(2); !slices.Equal(got, []string{"Film a02", "Film a04"}) {
		t.Errorf("next: %q", got)
	}
	// A week later, those without one are due again.
	before = now.Add(time.Second)
	if got := next(2); !slices.Equal(got, []string{"Film a00", "Film a01"}) {
		t.Errorf("a week later: %q", got)
	}
}

func TestPosterLookupSetting(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	other := xtreamSource("two")
	other.UserAgent, other.PublicOnly = "Box/1.0", true
	ids := addSources(t, s, xtreamSource("one"), other)
	on := func(want ...ArtSource) {
		t.Helper()
		if got, err := s.LookupSources(ctx); err != nil || !slices.Equal(got, want) {
			t.Errorf("sources looked up: %+v, %v; want %+v", got, err, want)
		}
	}
	on()
	if src, err := s.Source(ctx, ids["two"]); err != nil || src.PosterLookup {
		t.Errorf("a new source: %v, %v", src.PosterLookup, err)
	}
	if err := s.SetPosterLookup(ctx, ids["two"], true); err != nil {
		t.Fatal(err)
	}
	on(ArtSource{ID: ids["two"], Type: "xtream", UserAgent: "Box/1.0", PublicOnly: true})
	if src, err := s.Source(ctx, ids["two"]); err != nil || !src.PosterLookup {
		t.Errorf("turned on: %v, %v", src.PosterLookup, err)
	}
	if err := s.SetSourceEnabled(ctx, ids["two"], false); err != nil {
		t.Fatal(err)
	}
	on()
	if err := s.SetPosterLookup(ctx, 999, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such source: %v", err)
	}
}
