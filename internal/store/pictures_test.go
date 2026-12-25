// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
)

// pictureFilms are a fictional Xtream server's films: one with a poster,
// one without, one whose poster will not load, and SharedPicture that
// share one, a placeholder.
func pictureFilms(shared int) []LibraryTitle {
	out := []LibraryTitle{
		{Key: "1", Name: "Alpha", Year: 2020, Poster: "http://img.example/alpha.jpg"},
		{Key: "2", Name: "Bravo", Year: 2021},
		{Key: "3", Name: "Charlie", Year: 2022, Poster: "http://img.example/charlie.jpg",
			Summary: TitleSummary{Backdrop: "http://img.example/charlie-wide.jpg"}},
	}
	for i := range shared {
		out = append(out, LibraryTitle{Key: fmt.Sprint(10 + i), Name: fmt.Sprintf("Shared %d", i), Poster: "http://img.example/none.jpg"})
	}
	return out
}

func wantNames(ws []PictureWant) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Name)
	}
	return out
}

// tmdbFound is what TMDB says of a film it found, with its pictures.
func tmdbFound(id int64, name string, at time.Time) TMDBTitle {
	return TMDBTitle{ID: id, CheckedAt: at, Details: TitleDetails{Poster: "https://image.tmdb.org/t/p/w342/" + name + ".jpg",
		TitleSummary: TitleSummary{Backdrop: "https://image.tmdb.org/t/p/w1280/" + name + ".jpg"}}}
}

// TestTitlePictures checks which titles' pictures want replacing, how
// TMDB's take their place and give it back, and how what does not load is
// recorded (D143).
func TestTitlePictures(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	ids := addSources(t, s, xtreamSource("main"))
	src := ids["main"]
	at := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, pictureFilms(SharedPicture), at); err != nil {
		t.Fatal(err)
	}
	titles := titleIDs(t, s)
	poster := func(name string) (string, string) {
		t.Helper()
		ti, err := s.Title(ctx, titles[name])
		if err != nil {
			t.Fatal(err)
		}
		return ti.Poster, ti.Summary.Backdrop
	}

	// What wants replacing: no poster, and the shared one.
	ws, err := s.PictureWants(ctx, src, KindMovie, at, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := wantNames(ws); len(got) != 1+SharedPicture || got[0] != "Bravo" || got[1] != "Shared 0" {
		t.Fatalf("wants: %v", got)
	}
	// One fewer sharing it, and it is no placeholder.
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, pictureFilms(SharedPicture-1), at); err != nil {
		t.Fatal(err)
	}
	if ws, _ = s.PictureWants(ctx, src, KindMovie, at, 100); !reflect.DeepEqual(wantNames(ws), []string{"Bravo"}) {
		t.Fatalf("wants with fewer sharing: %v", wantNames(ws))
	}
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, pictureFilms(SharedPicture), at); err != nil {
		t.Fatal(err)
	}
	// Charlie's poster does not load.
	if err := s.PictureFailed(ctx, src, "http://img.example/charlie.jpg", at); err != nil {
		t.Fatal(err)
	}
	if ws, _ = s.PictureWants(ctx, src, KindMovie, at, 3); !reflect.DeepEqual(wantNames(ws), []string{"Bravo", "Charlie", "Shared 0"}) {
		t.Fatalf("wants with Charlie's failing: %v", wantNames(ws))
	}

	// TMDB found Bravo and Charlie, and not Shared 0.
	for name, tt := range map[string]TMDBTitle{"2": tmdbFound(41, "bravo", at), "3": tmdbFound(42, "charlie", at),
		"10": {CheckedAt: at}} {
		if err := s.SetTMDBTitle(ctx, src, KindMovie, name, tt); err != nil {
			t.Fatal(err)
		}
	}
	if ws, _ = s.PictureWants(ctx, src, KindMovie, at, 100); len(ws) != SharedPicture-1 || slices.Contains(wantNames(ws), "Shared 0") {
		t.Errorf("wants once asked: %v", wantNames(ws))
	}
	if ws, _ = s.PictureWants(ctx, src, KindMovie, at.Add(time.Second), 100); len(ws) != SharedPicture {
		t.Errorf("wants once a miss is due again: %v", wantNames(ws))
	}
	restored, filled, err := s.SettlePictures(ctx, src, KindMovie)
	if err != nil || restored != 0 || filled != 2 {
		t.Fatalf("settle: %d, %d, %v", restored, filled, err)
	}
	if p, b := poster("Bravo"); p != "https://image.tmdb.org/t/p/w342/bravo.jpg" || b != "https://image.tmdb.org/t/p/w1280/bravo.jpg" {
		t.Errorf("Bravo: %q, %q", p, b)
	}
	// Charlie keeps its own wide picture.
	ti, err := s.Title(ctx, titles["Charlie"])
	if err != nil || ti.Poster != "https://image.tmdb.org/t/p/w342/charlie.jpg" ||
		ti.Summary.Backdrop != "http://img.example/charlie-wide.jpg" {
		t.Errorf("Charlie: %+v, %v", ti, err)
	}
	page, _, err := s.TitlePage(ctx, KindMovie, 0, "Charlie", ByName, 0, 10, false, Sources{})
	if err != nil || len(page) != 1 || page[0].Poster != "https://image.tmdb.org/t/p/w342/charlie.jpg" {
		t.Errorf("Charlie's listing: %+v, %v", page, err)
	}
	page, _, _ = s.TitlePage(ctx, KindMovie, 0, "Bravo", ByName, 0, 10, false, Sources{})
	if len(page) != 1 || page[0].Summary.Backdrop != "https://image.tmdb.org/t/p/w1280/bravo.jpg" {
		t.Errorf("Bravo's listing: %+v", page)
	}
	posters, backdrops, _, err := s.TitleArt(ctx, titles["Bravo"])
	if err != nil || len(posters) != 1 || posters[0] != "https://image.tmdb.org/t/p/w342/bravo.jpg" || len(backdrops) != 1 {
		t.Errorf("Bravo's pictures: %v, %v, %v", posters, backdrops, err)
	}
	rows, err := s.SearchTitles(ctx, "Bravo", 10, Sources{})
	if err != nil || len(rows) != 1 || rows[0].Poster != "https://image.tmdb.org/t/p/w342/bravo.jpg" {
		t.Errorf("search: %+v, %v", rows, err)
	}
	if filled, failing, err := s.PictureCounts(ctx); filled != 2 || failing != 1 || err != nil {
		t.Errorf("counts: %d, %d, %v", filled, failing, err)
	}

	// A shared poster takes TMDB's as the run gives it.
	if err := s.SetPictureFill(ctx, titles["Shared 1"], "https://image.tmdb.org/t/p/w342/shared.jpg", ""); err != nil {
		t.Fatal(err)
	}
	// Charlie's poster loads again: its own comes back.
	due, err := s.PicturesToCheck(ctx, at.Add(time.Second), 10)
	if err != nil || len(due) != 1 || due[0].Address != "http://img.example/charlie.jpg" || due[0].SourceID != src {
		t.Fatalf("to check: %+v, %v", due, err)
	}
	if due, _ := s.PicturesToCheck(ctx, at, 10); len(due) != 0 {
		t.Errorf("checked too soon: %+v", due)
	}
	if err := s.PictureLoads(ctx, src, "http://img.example/charlie.jpg"); err != nil {
		t.Fatal(err)
	}
	if p, _ := poster("Charlie"); p != "http://img.example/charlie.jpg" {
		t.Errorf("Charlie once its poster loads: %q", p)
	}
	// A read in which Bravo has a poster gives it its own, and with fewer
	// sharing the placeholder, it is one no more.
	again := pictureFilms(SharedPicture - 1)
	again[1].Poster = "http://img.example/bravo.jpg"
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, again, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p, b := poster("Bravo"); p != "http://img.example/bravo.jpg" || b != "" {
		t.Errorf("Bravo with a poster of its own: %q, %q", p, b)
	}
	if p, _ := poster("Shared 1"); p != "http://img.example/none.jpg" {
		t.Errorf("Shared 1 with fewer sharing: %q", p)
	}
	// Charlie's and Shared 1's let TMDB's go.
	if restored, filled, err := s.SettlePictures(ctx, src, KindMovie); restored != 2 || filled != 0 || err != nil {
		t.Errorf("settle again: %d, %d, %v", restored, filled, err)
	}
	if p, _ := poster("Shared 1"); p != "http://img.example/none.jpg" {
		t.Errorf("Shared 1 after settling: %q", p)
	}

	// Off, or without TMDB's key, every title shows its own.
	if err := s.PictureFailed(ctx, src, "http://img.example/bravo.jpg", at); err != nil {
		t.Fatal(err)
	}
	if _, filled, _ := s.SettlePictures(ctx, src, KindMovie); filled != 1 {
		t.Errorf("Bravo's failing poster: %d filled", filled)
	}
	if err := s.SetTMDBPictures(ctx, true); err != nil {
		t.Fatal(err)
	}
	if on, err := s.TMDBPictures(ctx); !on || err != nil {
		t.Errorf("on: %v, %v", on, err)
	}
	if err := s.SetTMDBPictures(ctx, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := poster("Bravo"); p != "http://img.example/bravo.jpg" {
		t.Errorf("Bravo, off: %q", p)
	}
	if _, filled, _ := s.SettlePictures(ctx, src, KindMovie); filled != 1 {
		t.Errorf("Bravo again: %d filled", filled)
	}
	if err := s.SetTMDBKey(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := poster("Bravo"); p != "http://img.example/bravo.jpg" {
		t.Errorf("Bravo, without a key: %q", p)
	}
	// Checks are kept of the pictures that are some title's alone.
	if err := s.PictureFailed(ctx, src, "http://img.example/gone.jpg", at); err != nil {
		t.Fatal(err)
	}
	if _, failing, _ := s.PictureCounts(ctx); failing != 1 {
		t.Errorf("%d recorded, want Bravo's", failing)
	}
	again[1].Poster = "http://img.example/bravo-new.jpg"
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, again, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetPictureChecks(ctx); err != nil {
		t.Fatal(err)
	}
	if _, failing, _ := s.PictureCounts(ctx); failing != 0 {
		t.Errorf("%d checks kept of a poster that Bravo had", failing)
	}
}

// TestPosterShown checks which of a title's posters every list and the
// title itself show (D179): the list's, the details', TMDB's or none, as
// each comes, fails and turns out to be a placeholder.
func TestPosterShown(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	src := addSources(t, s, xtreamSource("main"))["main"]
	at := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	const placeholder = "http://img.example/none.jpg"
	read := func(films []LibraryTitle) map[string]int64 {
		t.Helper()
		if _, err := s.ApplyLibrary(ctx, src, KindMovie, []LibraryCategory{{Key: "7", Name: "Drama"}}, films, at); err != nil {
			t.Fatal(err)
		}
		return titleIDs(t, s)
	}
	films := pictureFilms(SharedPicture)
	for i := range films {
		films[i].Category, films[i].AddedAt = "7", at
	}
	titles := read(films)
	want := func(when, name, poster string) {
		t.Helper()
		ti, err := s.Title(ctx, titles[name])
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{"itself": ti.Poster}
		shelves, err := s.Shelves(ctx, KindMovie, EverySource)
		if err != nil || len(shelves) != 1 {
			t.Fatalf("shelves %+v, %v", shelves, err)
		}
		add := func(place string, rows []TitleRow, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				if r.ID == ti.ID {
					got[place] = r.Poster
				}
			}
		}
		rows, err := s.ShelfTitles(ctx, KindMovie, shelves[0].ID, ByAdded, EverySource)
		add("shelf", rows, err)
		rows, err = s.RecentTitles(ctx, KindMovie, 100, EverySource)
		add("recent", rows, err)
		rows, err = s.SearchTitles(ctx, name, 100, EverySource)
		add("search", rows, err)
		page, _, err := s.TitlePage(ctx, KindMovie, 0, name, ByName, 0, 100, false, EverySource)
		for _, l := range page {
			add("page", []TitleRow{l.TitleRow}, err)
		}
		if err := s.EachTitle(ctx, KindMovie, 0, false, EverySource, func(l TitleListing) error {
			add("list", []TitleRow{l.TitleRow}, nil)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, place := range []string{"itself", "shelf", "recent", "search", "page", "list"} {
			if p, ok := got[place]; !ok || p != poster {
				t.Errorf("%s, %s: %q in its %s, want %q", when, name, p, place, poster)
			}
		}
	}
	details := func(name string, d TitleDetails) {
		t.Helper()
		if err := s.SetMovieDetails(ctx, titles[name], d, "", at); err != nil {
			t.Fatal(err)
		}
	}
	failed := func(address string) {
		t.Helper()
		if err := s.PictureFailed(ctx, src, address, at); err != nil {
			t.Fatal(err)
		}
	}
	want("listed", "Alpha", "http://img.example/alpha.jpg")
	want("listed", "Bravo", "")
	want("listed", "Shared 0", "")

	// The details' are for a title whose list has none that can be shown.
	details("Alpha", TitleDetails{Poster: "http://img.example/alpha-big.jpg"})
	want("opened", "Alpha", "http://img.example/alpha.jpg")
	details("Bravo", TitleDetails{Poster: "http://img.example/bravo-big.jpg", OtherPoster: "http://img.example/bravo-small.jpg"})
	want("opened", "Bravo", "http://img.example/bravo-big.jpg")
	details("Shared 0", TitleDetails{Poster: placeholder, OtherPoster: "http://img.example/shared0.jpg"})
	want("opened", "Shared 0", "http://img.example/shared0.jpg")
	details("Shared 1", TitleDetails{Poster: placeholder})
	want("opened, with a placeholder again", "Shared 1", "")
	read(films)
	want("read again", "Bravo", "http://img.example/bravo-big.jpg")
	want("read again", "Shared 0", "http://img.example/shared0.jpg")

	// One that does not load gives way: to the details', to their second,
	// to TMDB's, whose own failures are nothing of the source's. With none
	// left, the list's stays, since its server may give it again.
	failed("http://img.example/alpha.jpg")
	want("not loading", "Alpha", "http://img.example/alpha-big.jpg")
	failed("http://img.example/bravo-big.jpg")
	want("not loading", "Bravo", "http://img.example/bravo-small.jpg")
	failed("http://img.example/bravo-small.jpg")
	want("neither loading", "Bravo", "")
	for _, name := range []string{"Alpha", "Bravo"} {
		if err := s.SetPictureFill(ctx, titles[name], "https://image.tmdb.org/t/p/w342/"+name+".jpg", ""); err != nil {
			t.Fatal(err)
		}
	}
	want("found on TMDB", "Alpha", "http://img.example/alpha-big.jpg")
	want("found on TMDB", "Bravo", "https://image.tmdb.org/t/p/w342/Bravo.jpg")
	failed("https://image.tmdb.org/t/p/w342/Bravo.jpg")
	if _, failing, err := s.PictureCounts(ctx); err != nil || failing != 3 {
		t.Errorf("%d recorded, %v; want the source's three", failing, err)
	}
	failed("http://img.example/charlie.jpg")
	want("not loading, with no other", "Charlie", "http://img.example/charlie.jpg")
	if err := s.ForgetPictureChecks(ctx); err != nil {
		t.Fatal(err)
	}
	want("once old checks are forgotten", "Alpha", "http://img.example/alpha-big.jpg")
	if err := s.PictureLoads(ctx, src, "http://img.example/alpha.jpg"); err != nil {
		t.Fatal(err)
	}
	want("loading again", "Alpha", "http://img.example/alpha.jpg")

	// The address of a poster that a player was given before still works,
	// whichever is shown now.
	posters, _, _, err := s.TitleArt(ctx, titles["Alpha"])
	if err != nil || !reflect.DeepEqual(posters, []string{"http://img.example/alpha.jpg", "http://img.example/alpha-big.jpg",
		"https://image.tmdb.org/t/p/w342/Alpha.jpg"}) {
		t.Errorf("Alpha's posters: %q, %v", posters, err)
	}

	// The details of one film after another name the same poster: with the
	// tenth, it is a placeholder, and one fewer makes it a poster again.
	const second = "http://img.example/other-none.jpg"
	for i := range SharedPicture {
		want("before the tenth", "Shared 2", map[bool]string{true: second}[i > 0])
		details(fmt.Sprintf("Shared %d", (i+2)%SharedPicture), TitleDetails{Poster: second})
	}
	want("with the tenth", "Shared 2", "")
	want("with the tenth", "Shared 1", "")
	details("Shared 1", TitleDetails{})
	want("with nine", "Shared 2", second)
	want("without any", "Shared 1", "")
	// Reads of the list agree with what changed a title at a time.
	read(films)
	want("read again", "Shared 2", second)
	want("read again", "Shared 1", "")
}

// TestPosterShownOfOwnServers checks that a poster that many films of a
// folder share, such as the one for all of a collection, is shown, and
// that the details' fills in where the list has none (D179).
func TestPosterShownOfOwnServers(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	src := addSources(t, s, source.Settings{Name: "main", Type: source.TypeFolder, URL: "/srv/films"})["main"]
	at := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	var films []LibraryTitle
	for i := range SharedPicture {
		films = append(films, LibraryTitle{Key: fmt.Sprint(i), Name: fmt.Sprintf("Shared %d", i), Poster: "folder:all.jpg"})
	}
	films = append(films, LibraryTitle{Key: "a", Name: "Alpha"})
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, films, at); err != nil {
		t.Fatal(err)
	}
	titles := titleIDs(t, s)
	if err := s.SetMovieDetails(ctx, titles["Alpha"], TitleDetails{Poster: "folder:alpha.jpg"}, "", at); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"Shared 3": "folder:all.jpg", "Alpha": "folder:alpha.jpg"} {
		if ti, err := s.Title(ctx, titles[name]); err != nil || ti.Poster != want {
			t.Errorf("%s: %q, %v; want %q", name, ti.Poster, err, want)
		}
	}
}

// TestPictureAddresses checks that every picture that something names is
// given, from each place where an address is kept, and nothing else.
func TestPictureAddresses(t *testing.T) {
	s, src, at := lineupSetup(t)
	ctx := context.Background()
	chs := grouped("Alpha", "Bravo")
	chs[0].Logo = "http://logos.example/alpha.png"
	apply(t, s, src, at, chs)
	alpha, bravo := entryNamed(t, s, "Alpha"), entryNamed(t, s, "Bravo")
	w, err := s.BeginGuide(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	w.SetIcon(alpha.ChannelID, "http://icons.example/alpha.png")
	if err := w.Commit(ctx, at, "own"); err != nil {
		t.Fatal(err)
	}
	g, err := s.AddGuide(ctx, GuideSettings{Name: "extra", Address: "http://guide.example/"}, at)
	if err != nil {
		t.Fatal(err)
	}
	readGuide(t, s, g, at, 0, []GuideListing{{XMLTVID: "bravo.example", Names: []string{"Bravo"}, Icon: "http://extra.example/bravo.png"}},
		nil, func(map[string]int64) []GuideMatch { return nil })
	hand := "http://logos.example/by-hand.png"
	if err := s.SetEntryLogo(ctx, DefaultLineupID, alpha.EntryID, &hand); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Evening Films", Logo: "http://logos.example/evening.png",
		Profile: "h264-720p", Rate: OwnRate24}, at); err != nil {
		t.Fatal(err)
	}

	lib := addSources(t, s, xtreamSource("films"))["films"]
	if _, err := s.ApplyLibrary(ctx, lib, KindMovie, nil, []LibraryTitle{
		{Key: "1", Name: "Charlie", Poster: "http://img.example/charlie.jpg", Summary: TitleSummary{Backdrop: "http://img.example/charlie-wide.jpg"}},
		{Key: "2", Name: "Delta"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, lib, KindSeries, nil, []LibraryTitle{{Key: "3", Name: "Echo"}}, at); err != nil {
		t.Fatal(err)
	}
	titles := titleIDs(t, s)
	if err := s.SetMovieDetails(ctx, titles["Charlie"], TitleDetails{Poster: "http://img.example/charlie-details.jpg",
		TitleSummary: TitleSummary{Backdrop: "http://img.example/charlie-details-wide.jpg"}}, "mkv", at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE titles SET poster_fill = 'https://image.tmdb.org/t/p/w342/delta.jpg',
		backdrop_fill = 'https://image.tmdb.org/t/p/w1280/delta.jpg' WHERE id = ?`, titles["Delta"]); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSeriesDetails(ctx, titles["Echo"], TitleDetails{}, []LibraryEpisode{
		{Key: "31", Season: 1, Number: 1, Name: "One", Container: "mkv", Picture: "http://img.example/echo-1.jpg"},
		{Key: "32", Season: 1, Number: 2, Name: "Two", Container: "mkv"},
	}, at); err != nil {
		t.Fatal(err)
	}

	// A rule's logo, as a rule would set it: the rules are applied again
	// as the lineup changes.
	if _, err := s.db.ExecContext(ctx, `UPDATE lineup_entries SET rule_logo = 'http://logos.example/by-rule.png' WHERE id = ?`,
		bravo.EntryID); err != nil {
		t.Fatal(err)
	}

	var got []string
	if err := s.PictureAddresses(ctx, func(address string) { got = append(got, address) }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	got = slices.Compact(got)
	want := []string{
		"http://extra.example/bravo.png", "http://icons.example/alpha.png",
		"http://img.example/charlie-details-wide.jpg", "http://img.example/charlie-details.jpg",
		"http://img.example/charlie-wide.jpg", "http://img.example/charlie.jpg", "http://img.example/echo-1.jpg",
		"http://logos.example/alpha.png", "http://logos.example/by-hand.png", "http://logos.example/by-rule.png",
		"http://logos.example/evening.png",
		"https://image.tmdb.org/t/p/w1280/delta.jpg", "https://image.tmdb.org/t/p/w342/delta.jpg",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("addresses %q\nwant %q", got, want)
	}
}
