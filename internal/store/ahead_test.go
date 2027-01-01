// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
)

// TestAheadAfterChanges checks what reading a portal ahead does once the
// portal stops listing a category, and lists it again, and once the
// portal's address changes: the category is read again from its start, and
// its films keep their IDs (D204).
func TestAheadAfterChanges(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, newPath(t))
	s.UseKey(secrets.NewRandomBox())
	src, err := s.AddSource(ctx, portalSource("main"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	list := func(keys ...string) {
		t.Helper()
		var categories []LibraryCategory
		for _, key := range keys {
			categories = append(categories, LibraryCategory{Key: key, Name: "Shelf " + key})
		}
		if err := s.ApplyPortalCategories(ctx, src, KindMovie, categories, at); err != nil {
			t.Fatal(err)
		}
	}
	category := func(key string) AheadCategory {
		t.Helper()
		all, err := s.AheadCategories(ctx, src)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range all {
			if c.Key == key {
				return c
			}
		}
		t.Fatalf("no %s in %+v", key, all)
		return AheadCategory{}
	}
	read := func(key string, first int) {
		t.Helper()
		c := category(key)
		if err := s.BeginAhead(ctx, c.ID, at); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ApplyPortalPageAhead(ctx, c.ID, 1, portalItems(first, 3, -1), 3, at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishAhead(ctx, c.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	shown := func() int {
		t.Helper()
		n := 0
		if err := s.EachTitle(ctx, KindMovie, 0, false, EverySource, func(TitleListing) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	list("vod:1", "vod:2")
	if n, err := s.PickAhead(ctx, src, KindMovie, map[string]bool{"vod:1": true, "vod:2": true, "vod:3": true}); err != nil || n != 2 {
		t.Fatalf("picked %d, %v", n, err)
	}
	read("vod:1", 1001)
	read("vod:2", 2001)
	ids := titleIDs(t, s)
	if c := category("vod:2"); !c.At.Equal(at) || !c.From.IsZero() || c.Expected != 3 || shown() != 6 {
		t.Fatalf("read whole: %+v, %d films", c, shown())
	}

	// The category goes, and comes back two days later.
	at = at.Add(24 * time.Hour)
	list("vod:1")
	if err := s.TidyPortal(ctx, src, at); err != nil {
		t.Fatal(err)
	}
	if n := shown(); n != 3 {
		t.Errorf("without the category, %d films", n)
	}
	at = at.Add(48 * time.Hour)
	list("vod:1", "vod:2")
	if c := category("vod:2"); !c.At.IsZero() {
		t.Errorf("back: %+v", c)
	}
	if p, err := s.NextAheadPage(ctx, category("vod:2").ID, at.Add(-24*time.Hour)); err != nil || p != 1 {
		t.Errorf("back: the next page is %d, %v", p, err)
	}
	read("vod:2", 2001)
	if got := titleIDs(t, s); got["Film 2001"] != ids["Film 2001"] || shown() != 6 {
		t.Errorf("back: IDs %v, had %v", got, ids)
	}

	// One that stays away goes for good after the grace, with its films.
	list("vod:1")
	for range 2 {
		if err := s.TidyPortal(ctx, src, at); err != nil {
			t.Fatal(err)
		}
		at = at.Add(LibraryGrace + time.Hour)
	}
	if got := titleIDs(t, s); len(got) != 3 {
		t.Errorf("after the grace: %v", got)
	}

	// Another address: what is there stays, and is read again.
	moved := portalSource("main")
	moved.URL = "http://other.example/c/"
	if err := s.UpdateSource(ctx, src, moved); err != nil {
		t.Fatal(err)
	}
	c := category("vod:1")
	if read, whole, err := s.PortalPageReadAt(ctx, c.ID, 1); err != nil || !whole || at.Sub(read) < 24*time.Hour {
		t.Errorf("its page was read at %v, %v, %v", read, whole, err)
	}
	if !c.At.IsZero() || shown() != 3 {
		t.Errorf("at another address: %+v, %d films", c, shown())
	}
	// A title whose category is gone comes to the one that lists it.
	if _, err := s.db.Exec("UPDATE titles SET category_id = NULL WHERE id = ?", ids["Film 1001"]); err != nil {
		t.Fatal(err)
	}
	read("vod:1", 1001)
	if titles, err := s.PortalTitles(ctx, c.ID, 0, 3); err != nil || len(titles) != 3 || titles[0].ID != ids["Film 1001"] {
		t.Errorf("a title without a category: %+v, %v", titles, err)
	}
	// A new name alone changes nothing of it.
	read("vod:1", 1001)
	if err := s.UpdateSource(ctx, src, source.Settings{Name: "renamed", Type: source.TypeStalker}); err != nil {
		t.Fatal(err)
	}
	if c := category("vod:1"); c.At.IsZero() {
		t.Errorf("renamed: %+v", c)
	}
}
