// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// adminShelves returns the shelves as the admin lists them: name, count,
// and what is set of them.
func adminShelves(t *testing.T, s *Store, kind string) []string {
	t.Helper()
	shelves, err := s.LibraryShelves(context.Background(), kind)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, sh := range shelves {
		line := sh.Name + " " + sh.Key + " " + strings.Join(sh.Sources, "+")
		if sh.Hidden {
			line += " hidden"
		}
		if sh.Renamed() {
			line += " renamed"
		}
		if sh.Placed {
			line += " placed"
		}
		out = append(out, line)
	}
	return out
}

// TestShelfSettings hides, renames and orders shelves, and hides titles, as
// the administrator does (D79): devices see the result, the admin sees
// everything, and the settings outlast a read of the sources.
func TestShelfSettings(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	ids := addSources(t, s, xtreamSource("main"), xtreamSource("one"), portalSource("portal"))
	at := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	if _, err := s.ApplyLibrary(ctx, ids["main"], KindMovie, filmCategories, films, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, ids["one"], KindMovie, []LibraryCategory{{Key: "1", Name: "Drama"}},
		[]LibraryTitle{{Key: "77", Category: "1", Name: "Other Drama"}}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyPortalCategories(ctx, ids["portal"], KindMovie, []LibraryCategory{{Key: "vod:1", Name: "Kids"}}, at); err != nil {
		t.Fatal(err)
	}
	shelves, _ := s.Shelves(ctx, KindMovie, EverySource)
	kids := shelves[2]
	if err := s.ApplyPortalPage(ctx, kids.ID, 1, portalItems(1001, 3, -1), 3, at); err != nil {
		t.Fatal(err)
	}
	if got, want := shelfNames(t, s, KindMovie), []string{"Drama 3 false", "Comedy 1 false", "Kids 3 true"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("shelves %q, want %q", got, want)
	}
	if got, want := adminShelves(t, s, KindMovie), []string{"Drama name:Drama main+one", "Comedy name:Comedy main",
		"Kids category:" + itoa(kids.ID) + " portal"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("admin shelves %q, want %q", got, want)
	}
	byName := titleIDs(t, s)

	// Hidden: Drama, from both sources, and its titles everywhere.
	if err := s.SetShelfHidden(ctx, KindMovie, "name:Drama", true); err != nil {
		t.Fatal(err)
	}
	if got, want := shelfNames(t, s, KindMovie), []string{"Comedy 1 false", "Kids 3 true"}; !reflect.DeepEqual(got, want) {
		t.Errorf("shelves with Drama hidden %q, want %q", got, want)
	}
	if found, _ := s.SearchTitles(ctx, "drama", 10, EverySource); len(found) != 0 {
		t.Errorf("found on a hidden shelf: %q", names(found))
	}
	if _, err := s.Title(ctx, byName["The Long Field"]); !errors.Is(err, ErrNotFound) {
		t.Errorf("a title on a hidden shelf: %v", err)
	}
	if _, err := s.PlayableMovie(ctx, byName["Other Drama"]); !errors.Is(err, ErrNotFound) {
		t.Errorf("playing a title on a hidden shelf: %v", err)
	}
	if recent, _ := s.RecentTitles(ctx, KindMovie, 10, EverySource); reflect.DeepEqual(names(recent), []string{}) ||
		strings.Contains(strings.Join(names(recent), ","), "Long Field") {
		t.Errorf("recent %q", names(recent))
	}
	if got := adminShelves(t, s, KindMovie)[0]; got != "Drama name:Drama main+one hidden" {
		t.Errorf("the admin's Drama: %q", got)
	}

	// Renamed, and put in places of their own.
	if err := s.RenameShelf(ctx, KindMovie, "name:Comedy", "  Laughs "); err != nil {
		t.Fatal(err)
	}
	if err := s.PlaceShelves(ctx, KindMovie, []string{"category:" + itoa(kids.ID), "name:Comedy"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetShelfHidden(ctx, KindMovie, "name:Drama", false); err != nil {
		t.Fatal(err)
	}
	if got, want := shelfNames(t, s, KindMovie), []string{"Kids 3 true", "Laughs 1 false", "Drama 3 false"}; !reflect.DeepEqual(got, want) {
		t.Errorf("shelves renamed and placed %q, want %q", got, want)
	}
	if got, want := adminShelves(t, s, KindMovie), []string{"Kids category:" + itoa(kids.ID) + " portal placed",
		"Laughs name:Comedy main renamed placed", "Drama name:Drama main+one"}; !reflect.DeepEqual(got, want) {
		t.Errorf("admin shelves %q, want %q", got, want)
	}
	shelves, _ = s.Shelves(ctx, KindMovie, EverySource)
	if rows, err := s.ShelfTitles(ctx, KindMovie, shelves[1].ID, ByName, EverySource); err != nil || !reflect.DeepEqual(names(rows), []string{"quiet harbour"}) {
		t.Errorf("the renamed shelf's titles %q, %v", names(rows), err)
	}

	// A title hidden on its own; the admin still lists it.
	if n, err := s.SetTitlesHidden(ctx, []int64{byName["Around 100% of_it"], 99999}, true); err != nil || n != 1 {
		t.Fatalf("hid %d, %v", n, err)
	}
	if rows, _ := s.ShelfTitles(ctx, KindMovie, shelves[2].ID, ByName, EverySource); !reflect.DeepEqual(names(rows), []string{"Other Drama", "The Long Field"}) {
		t.Errorf("titles with one hidden %q", names(rows))
	}
	drama, err := s.LibraryShelf(ctx, KindMovie, shelves[2].ID)
	if err != nil || drama.Titles != 3 || drama.HiddenTitles != 1 || drama.Own != "Drama" || drama.Renamed() {
		t.Fatalf("the admin's shelf %+v, %v", drama, err)
	}
	listed, total, err := s.AdminTitles(ctx, TitleQuery{Kind: KindMovie, Shelf: &drama}, 0, 10)
	if err != nil || total != 3 || len(listed) != 3 || listed[0].Name != "Around 100% of_it" || !listed[0].Hidden ||
		listed[0].Source != "main" || listed[0].Shelf != "Drama" || listed[1].Name != "Other Drama" || listed[1].Source != "one" ||
		listed[1].Hidden {
		t.Errorf("admin titles %+v, %d, %v", listed, total, err)
	}
	if a, err := s.AdminTitleByID(ctx, byName["Around 100% of_it"]); err != nil || !a.Hidden {
		t.Errorf("a hidden title for the admin %+v, %v", a, err)
	}
	if listed, total, _ := s.AdminTitles(ctx, TitleQuery{Kind: KindMovie, Text: "FILM 100"}, 1, 1); total != 3 || len(listed) != 1 || listed[0].Name != "Film 1002" {
		t.Errorf("searched %+v, %d", listed, total)
	}
	kidsShelf, _ := s.LibraryShelf(ctx, KindMovie, kids.ID)
	if listed, total, _ := s.AdminTitles(ctx, TitleQuery{Kind: KindMovie, Shelf: &kidsShelf}, 0, 10); total != 3 || len(listed) != 3 {
		t.Errorf("the portal's shelf %+v, %d", listed, total)
	}

	// A read of the source keeps what was set.
	if _, err := s.ApplyLibrary(ctx, ids["main"], KindMovie, filmCategories, films, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, want := shelfNames(t, s, KindMovie), []string{"Kids 3 true", "Laughs 1 false", "Drama 2 false"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after a read %q, want %q", got, want)
	}

	// A portal's shelf hidden is gone for devices.
	if err := s.SetShelfHidden(ctx, KindMovie, "category:"+itoa(kids.ID), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PortalCategory(ctx, KindMovie, kids.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a hidden portal shelf: %v", err)
	}
	if part, _ := s.PortalTitles(ctx, kids.ID, 1, 3); len(part) != 0 {
		t.Errorf("a hidden portal shelf's titles %q", listingNames(part))
	}

	// Names given back, and the sources' order.
	if err := s.RenameShelf(ctx, KindMovie, "name:Comedy", "Comedy"); err != nil {
		t.Fatal(err)
	}
	if err := s.PlaceShelves(ctx, KindMovie, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := shelfNames(t, s, KindMovie), []string{"Drama 2 false", "Comedy 1 false"}; !reflect.DeepEqual(got, want) {
		t.Errorf("given back %q, want %q", got, want)
	}
	for _, bad := range []string{strings.Repeat("x", MaxShelfName+1), "tab\there"} {
		if err := s.RenameShelf(ctx, KindMovie, "name:Comedy", bad); !errors.Is(err, ErrBadName) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	var settings int
	if err := s.db.QueryRow("SELECT count(*) FROM shelf_settings").Scan(&settings); err != nil || settings != 1 {
		t.Errorf("%d shelf settings left, %v", settings, err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// adminNames returns the names of the titles that a query is for, in order.
func adminNames(t *testing.T, s *Store, q TitleQuery) []string {
	t.Helper()
	titles, total, err := s.AdminTitles(context.Background(), q, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(titles) {
		t.Errorf("%+v: %d titles of %d", q, len(titles), total)
	}
	out := []string{}
	for _, ti := range titles {
		out = append(out, ti.Name)
	}
	return out
}

// TestAdminTitleLists lists the films and the series in the admin's orders,
// and those to sort out together (D192).
func TestAdminTitleLists(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	id := addSources(t, s, xtreamSource("main"))["main"]
	at := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	if _, err := s.ApplyLibrary(ctx, id, KindMovie, filmCategories, films, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, id, KindSeries, []LibraryCategory{{Key: "31", Name: "Nature"}}, []LibraryTitle{
		{Key: "6001", Category: "31", Name: "Coastline", Year: 2021, Poster: "http://img.example/6001.jpg",
			AddedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}}, at); err != nil {
		t.Fatal(err)
	}
	byName := titleIDs(t, s)
	if _, err := s.SetTitlesHidden(ctx, []int64{byName["quiet harbour"], byName["Coastline"]}, true); err != nil {
		t.Fatal(err)
	}
	// The series' poster did not load.
	if err := s.PictureFailed(ctx, id, "http://img.example/6001.jpg", at); err != nil {
		t.Fatal(err)
	}

	since := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		what string
		q    TitleQuery
		want []string
	}{
		{"both by name", TitleQuery{}, []string{"Around 100% of_it", "Coastline", "Lost Reel", "quiet harbour", "The Long Field"}},
		{"the films by what was added", TitleQuery{Kind: KindMovie, Order: ByAdded}, []string{"quiet harbour", "Around 100% of_it", "The Long Field", "Lost Reel"}},
		{"both by year", TitleQuery{Order: ByYear}, []string{"The Long Field", "Coastline", "quiet harbour", "Around 100% of_it", "Lost Reel"}},
		{"added since", TitleQuery{Kind: KindMovie, List: TitlesRecent, Since: since}, []string{"Around 100% of_it", "quiet harbour"}},
		{"without a poster", TitleQuery{List: TitlesNoPoster}, []string{"Around 100% of_it", "Coastline", "Lost Reel", "quiet harbour"}},
		{"films without one", TitleQuery{Kind: KindMovie, List: TitlesNoPoster, Text: "reel"}, []string{"Lost Reel"}},
		{"hidden", TitleQuery{List: TitlesHidden}, []string{"Coastline", "quiet harbour"}},
	} {
		if got := adminNames(t, s, c.q); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
	for _, q := range []TitleQuery{{Kind: "song"}, {List: "lost"}} {
		if _, _, err := s.AdminTitles(ctx, q, 0, 10); err == nil {
			t.Errorf("%+v: no error", q)
		}
	}
	movies, series, err := s.AdminTitleCounts(ctx, since)
	if want := (TitleCounts{All: 4, Recent: 2, NoPoster: 3, Hidden: 1}); err != nil || movies != want {
		t.Errorf("films %+v, want %+v, %v", movies, want, err)
	}
	if want := (TitleCounts{All: 1, NoPoster: 1, Hidden: 1}); series != want {
		t.Errorf("series %+v, want %+v", series, want)
	}
}

// TestAdminTitlePage says all that the admin shows of a title, hidden or
// not: where its poster comes from, its episodes, and who watched it (D192).
func TestAdminTitlePage(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	id := addSources(t, s, xtreamSource("main"))["main"]
	at := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	if _, err := s.ApplyLibrary(ctx, id, KindMovie, filmCategories, films, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, id, KindSeries, nil, []LibraryTitle{{Key: "6001", Name: "Coastline"}}, at); err != nil {
		t.Fatal(err)
	}
	byName := titleIDs(t, s)
	field, coast := byName["The Long Field"], byName["Coastline"]
	if err := s.SetSeriesDetails(ctx, coast, TitleDetails{}, []LibraryEpisode{{Key: "1", Season: 1, Number: 1}, {Key: "2", Season: 1, Number: 2},
		{Key: "3", Season: 2, Number: 1}}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPictureFill(ctx, byName["quiet harbour"], "https://image.tmdb.org/t/p/w342/harbour.jpg", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTitlesHidden(ctx, []int64{field, byName["quiet harbour"]}, true); err != nil {
		t.Fatal(err)
	}

	p, err := s.AdminTitlePageByID(ctx, field)
	if err != nil || !p.Hidden || p.Title.Name != "The Long Field" || p.Title.Year != 2024 || p.Title.Summary.Genre != "Drama" ||
		p.PosterFrom != PosterFromSource || p.PosterFailed || p.CanPlayOwn || p.Seasons != 0 || len(p.Watched) != 0 {
		t.Errorf("a hidden film %+v, %v", p, err)
	}
	if p, err := s.AdminTitlePageByID(ctx, byName["quiet harbour"]); err != nil || p.PosterFrom != PosterFromTMDB {
		t.Errorf("a poster that TMDB gave: from %q, %v", p.PosterFrom, err)
	}
	if p, err := s.AdminTitlePageByID(ctx, byName["Lost Reel"]); err != nil || p.PosterFrom != "" || p.PosterFailed {
		t.Errorf("no poster: from %q, failed %v, %v", p.PosterFrom, p.PosterFailed, err)
	}
	if _, err := s.AdminTitlePageByID(ctx, 99999); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such title: %v", err)
	}

	// Its poster is the admin's to show while it is hidden, and is not the
	// devices'.
	if posters, _, src, err := s.AdminTitleArt(ctx, field); err != nil || !reflect.DeepEqual(posters, []string{"http://img.example/5001.jpg"}) || src.ID != id {
		t.Errorf("the admin's picture %q, %+v, %v", posters, src, err)
	}
	if _, _, _, err := s.TitleArt(ctx, field); !errors.Is(err, ErrNotFound) {
		t.Errorf("a device's picture of a hidden title: %v", err)
	}
	if err := s.PictureFailed(ctx, id, "http://img.example/5001.jpg", at); err != nil {
		t.Fatal(err)
	}
	if p, err := s.AdminTitlePageByID(ctx, field); err != nil || !p.PosterFailed {
		t.Errorf("a poster that did not load: %+v, %v", p, err)
	}

	// Who watched: each profile once, by the episode it watched last.
	account, err := s.AddAccount(ctx, "Upstairs")
	if err != nil {
		t.Fatal(err)
	}
	first := kidsProfile(t, s, account.ID)
	second, err := s.AddProfile(ctx, account.ID, "Alex")
	if err != nil {
		t.Fatal(err)
	}
	episodes, err := s.Episodes(ctx, coast)
	if err != nil || len(episodes) != 3 {
		t.Fatalf("episodes %+v, %v", episodes, err)
	}
	for _, w := range []struct {
		profile int64
		p       Progress
	}{
		{first, Progress{EpisodeID: episodes[0].ID, Finished: true, Duration: 3000, WatchedAt: at}},
		{first, Progress{EpisodeID: episodes[2].ID, Position: 600, Duration: 3000, WatchedAt: at.Add(time.Hour)}},
		{second.ID, Progress{EpisodeID: episodes[1].ID, Position: 900, WatchedAt: at.Add(2 * time.Hour)}},
	} {
		w.p.TitleID = coast
		if err := s.SetProgress(ctx, w.profile, w.p); err != nil {
			t.Fatal(err)
		}
	}
	p, err = s.AdminTitlePageByID(ctx, coast)
	if err != nil || p.Seasons != 2 || p.Episodes != 3 || len(p.Watched) != 2 {
		t.Fatalf("a series %+v, %v", p, err)
	}
	if w := p.Watched[0]; w.Profile != "Alex" || w.Only || w.Season != 1 || w.Number != 2 || w.Position != 900 || w.Duration != 0 ||
		!w.At.Equal(at.Add(2*time.Hour)) {
		t.Errorf("the latest %+v", w)
	}
	if w := p.Watched[1]; w.Account != account.Name || w.Season != 2 || w.Number != 1 || w.Position != 600 || w.Finished {
		t.Errorf("the one before %+v", w)
	}
}
