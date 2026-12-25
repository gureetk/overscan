// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/streamprofile"
)

// ownLibrary makes a Jellyfin server with two films and a series of two
// seasons, a folder with a film, and an Xtream server with a film, and
// returns the titles' IDs by name and the sources' IDs.
func ownLibrary(t *testing.T, s *Store) (titles map[string]int64, jellyfin, folder, xtream int64) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	var err error
	if jellyfin, err = s.AddSource(ctx, source.Settings{Name: "den", Type: source.TypeJellyfin,
		URL: "http://jellyfin.example:8096", Password: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	if folder, err = s.AddSource(ctx, source.Settings{Name: "films", Type: source.TypeFolder, URL: "/srv/media/Films"}); err != nil {
		t.Fatal(err)
	}
	xtream = addSources(t, s, xtreamSource("main"))["main"]
	if _, err := s.ApplyLibrary(ctx, jellyfin, KindMovie, []LibraryCategory{{Key: "lib1", Name: "Films"}}, []LibraryTitle{
		{Key: "f1", Category: "lib1", Name: "Quiet Harbour", Container: "mkv"},
		{Key: "f2", Category: "lib1", Name: "Long Field", Container: "mp4"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, jellyfin, KindSeries, []LibraryCategory{{Key: "lib2", Name: "Shows"}}, []LibraryTitle{
		{Key: "s1", Category: "lib2", Name: "Coastline"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, folder, KindMovie, []LibraryCategory{{Key: "folder", Name: "Films"}}, []LibraryTitle{
		{Key: "Old Reel (1950)/Old Reel.mkv", Category: "folder", Name: "Old Reel", Container: "mkv"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyLibrary(ctx, xtream, KindMovie, []LibraryCategory{{Key: "9", Name: "Cinema"}}, []LibraryTitle{
		{Key: "900", Category: "9", Name: "Provider Film", Container: "mkv"},
	}, at); err != nil {
		t.Fatal(err)
	}
	titles = titleIDs(t, s)
	if err := s.SetSeriesDetails(ctx, titles["Coastline"], TitleDetails{}, []LibraryEpisode{
		{Key: "e3", Season: 2, Number: 1, Name: "Tide", Duration: 1500},
		{Key: "e1", Season: 1, Number: 1, Name: "Pilot", Duration: 1320},
		{Key: "e2", Season: 1, Number: 2, Name: "Fog", Duration: 1380},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMovieDetails(ctx, titles["Quiet Harbour"], TitleDetails{Duration: 5400}, "mkv", at); err != nil {
		t.Fatal(err)
	}
	return titles, jellyfin, folder, xtream
}

func episodeID(t *testing.T, s *Store, title int64, season, number int) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRow("SELECT id FROM episodes WHERE title_id = ? AND season = ? AND number = ?", title, season, number).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestOwnChannels(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	// A household that makes no channel has no built-in source.
	if _, ok, err := s.OwnSource(ctx); ok || err != nil {
		t.Fatalf("a built-in source before any channel: %v, %v", ok, err)
	}
	titles, jellyfin, folder, xtream := ownLibrary(t, s)
	// A source of the household's already has the built-in source's name.
	addSources(t, s, testSource(OwnSourceName, 1, ""))

	var pe *PickError
	for _, bad := range []OwnChannel{
		{Name: " ", Profile: "h264-720p", Rate: OwnRate25},
		{Name: "Films", Profile: "source", Rate: OwnRate25},
		{Name: "Films", Profile: "nothing", Rate: OwnRate25},
		{Name: "Films", Profile: "h264-720p", Rate: "50"},
		{Name: "Films", Profile: "h264-720p", Rate: OwnRate25, Logo: "file:///etc/passwd"},
		{Name: "Films", Profile: "h264-720p", Rate: OwnRate25, Number: -1},
	} {
		if _, err := s.AddOwnChannel(ctx, bad, at); !errors.As(err, &pe) {
			t.Errorf("AddOwnChannel(%+v) = %v, want a PickError", bad, err)
		}
	}
	if _, ok, _ := s.OwnSource(ctx); ok {
		t.Fatal("a refused channel made the built-in source")
	}

	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Evening Films", Logo: "http://logos.example/evening.png",
		Number: 701, Profile: "h264-720p", Rate: OwnRate24}, at)
	if err != nil {
		t.Fatal(err)
	}
	ownID, ok, err := s.OwnSource(ctx)
	if !ok || err != nil {
		t.Fatalf("no built-in source: %v", err)
	}
	if _, name, _, err := s.OwnSourceNamed(ctx); err != nil || name != OwnSourceName+"-2" {
		t.Errorf("the built-in source is named %q, %v", name, err)
	}
	var typ string
	var limit int
	if err := s.db.QueryRow("SELECT type, max_connections FROM sources WHERE id = ?", ownID).Scan(&typ, &limit); err != nil ||
		typ != source.TypeOwn || limit != 0 {
		t.Errorf("the built-in source: %s, %d, %v", typ, limit, err)
	}
	// It is not one that the admin changes.
	if _, err := s.Source(ctx, ownID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Source(the built-in source): %v", err)
	}
	if err := s.DeleteSource(ctx, ownID); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteSource(the built-in source): %v", err)
	}
	if err := s.SetSourceEnabled(ctx, ownID, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetSourceEnabled(the built-in source): %v", err)
	}
	if err := s.UpdateSource(ctx, ownID, source.Settings{Name: "renamed", Type: source.TypeM3U, URL: "http://provider.example/a.m3u"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateSource(the built-in source): %v", err)
	}
	list, err := s.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Type == source.TypeOwn {
			t.Error("Sources lists the built-in source")
		}
	}

	// Its channel joins the lineup under the number it would like, in a
	// group of the household's channels.
	lineup, err := s.LineupChannels(ctx, DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	var entry LineupChannel
	for _, c := range lineup {
		if c.SourceID == ownID {
			entry = c
		}
	}
	if entry.Name != "Evening Films" || entry.Number != 701 || entry.Group != OwnCategory || entry.Locked {
		t.Errorf("the lineup's channel: %+v", entry)
	}
	p, err := s.PlayableEntry(ctx, entry.EntryID)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := OwnChannelID(p.StreamURL); !ok || got != id {
		t.Errorf("the channel plays %q, want own channel %d", p.StreamURL, id)
	}

	// What it plays: never a provider's film.
	if err := s.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickFilm, TitleID: titles["Provider Film"]}}, at); !errors.As(err, &pe) {
		t.Errorf("a provider's film: %v", err)
	}
	if err := s.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickSeries, TitleID: titles["Quiet Harbour"]}}, at); !errors.As(err, &pe) {
		t.Errorf("a film as a series: %v", err)
	}
	fog := episodeID(t, s, titles["Coastline"], 1, 2)
	picks := []OwnPick{
		{Kind: PickSeason, TitleID: titles["Coastline"], Season: 1},
		{Kind: PickFilm, TitleID: titles["Quiet Harbour"]},
		{Kind: PickFilm, TitleID: titles["Old Reel"]},
		{Kind: PickEpisode, EpisodeID: fog},
		{Kind: PickSeries, TitleID: titles["Coastline"]},
	}
	if err := s.SetOwnPicks(ctx, id, picks, at); err != nil {
		t.Fatal(err)
	}
	c, err := s.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, p := range c.Picks {
		shown = append(shown, p.Kind+": "+p.Name+" ("+p.Source+")")
	}
	want := []string{"season: Coastline, season 1 (den)", "film: Quiet Harbour (den)", "film: Old Reel (films)",
		"episode: Coastline S1 E2 (den)", "series: Coastline (den)"}
	if !reflect.DeepEqual(shown, want) || c.PickCount != 5 || c.ChannelID != entry.ChannelID {
		t.Errorf("picks %q (%d), channel %d; want %q", shown, c.PickCount, c.ChannelID, want)
	}
	items, err := s.OwnItems(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	type item struct {
		name   string
		length float64
	}
	var got []item
	for _, it := range items {
		got = append(got, item{it.Name, it.Length})
	}
	wantItems := []item{{"Coastline S1 E1", 1320}, {"Coastline S1 E2", 1380}, {"Quiet Harbour", 5400}, {"Old Reel", 0},
		{"Coastline S1 E2", 1380}, {"Coastline S1 E1", 1320}, {"Coastline S1 E2", 1380}, {"Coastline S2 E1", 1500}}
	if !reflect.DeepEqual(got, wantItems) {
		t.Errorf("items %v, want %v", got, wantItems)
	}
	// A folder's file has a length once measured, and a measure wins over
	// what a media server said.
	if err := s.SetMedia(ctx, titles["Old Reel"], 0, media.Info{Format: "matroska", Duration: 4321.5}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMedia(ctx, titles["Quiet Harbour"], 0, media.Info{Format: "matroska", Duration: 5399.25}, at); err != nil {
		t.Fatal(err)
	}
	items, _ = s.OwnItems(ctx, id)
	if items[2].Length != 5399.25 || !items[2].Measured || items[3].Length != 4321.5 || !items[3].Measured || items[0].Measured {
		t.Errorf("measured items %+v", items[:4])
	}
	if srcs, err := s.OwnSources(ctx, id); err != nil || !reflect.DeepEqual(srcs, []int64{jellyfin, folder}) {
		t.Errorf("sources %v, %v; want %v", srcs, err, []int64{jellyfin, folder})
	}
	series, err := s.OwnSeries(ctx, id)
	if err != nil || len(series) != 1 || series[titles["Coastline"]].IsZero() {
		t.Errorf("series %v, %v", series, err)
	}
	_ = xtream

	// A locked film locks the channel.
	if _, err := s.db.Exec("UPDATE titles SET locked = 1 WHERE id = ?", titles["Quiet Harbour"]); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PlayableEntry(ctx, entry.EntryID); err != nil || !p.Locked {
		t.Errorf("with a locked film: %+v, %v", p, err)
	}
	if _, err := s.db.Exec("UPDATE titles SET locked = 0 WHERE id = ?", titles["Quiet Harbour"]); err != nil {
		t.Fatal(err)
	}

	// The profile names the channel: its new name follows, and it cannot
	// be removed.
	small := streamprofile.Profile{Name: "small", Made: true, Codec: streamprofile.H264, MaxLines: 576,
		Quality: streamprofile.Low, FrameRate: streamprofile.RateSource, Sound: streamprofile.SoundAAC}
	if err := s.AddTranscodeProfile(ctx, small); err != nil {
		t.Fatal(err)
	}
	c.Profile = "small"
	if err := s.ChangeOwnChannel(ctx, c, at); err != nil {
		t.Fatal(err)
	}
	small.Name = "smaller"
	if err := s.ChangeTranscodeProfile(ctx, "small", small); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.OwnChannel(ctx, id); c.Profile != "smaller" {
		t.Errorf("profile after the rename: %q", c.Profile)
	}
	if u, err := s.TranscodeProfileUses(ctx, "smaller"); err != nil || u.OwnChannels != 1 || u.String() != "1 own channel" {
		t.Errorf("uses %+v, %v", u, err)
	}
	if err := s.RemoveTranscodeProfile(ctx, "smaller"); !errors.Is(err, ErrProfileInUse) {
		t.Errorf("removing a profile that a channel names: %v", err)
	}

	// A second channel, and the order.
	id2, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Mornings", Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.OwnChannels(ctx)
	if err != nil || len(all) != 2 || all[0].ID != id || all[1].ID != id2 || all[0].PickCount != 5 || all[1].Position != 2 {
		t.Errorf("own channels %+v, %v", all, err)
	}

	// Removing one takes its channel out of the lineup.
	if err := s.RemoveOwnChannel(ctx, id2, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	lineup, _ = s.LineupChannels(ctx, DefaultLineupID)
	for _, c := range lineup {
		if c.Name == "Mornings" {
			t.Error("a removed channel stays in the lineup")
		}
	}
	if err := s.RemoveOwnChannel(ctx, id2, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing it again: %v", err)
	}
}

// ownEntry returns the lineup entry of own channel id in the default
// lineup.
func ownEntry(t *testing.T, s *Store, id int64) int64 {
	t.Helper()
	ctx := context.Background()
	own, err := s.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	lineup, err := s.LineupChannels(ctx, DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range lineup {
		if c.ChannelID == own.ChannelID {
			return c.EntryID
		}
	}
	t.Fatalf("own channel %d is not in the lineup", id)
	return 0
}

// An own channel plays only what is listed by library sources that are on:
// what a source that is turned off lists stays picked, plays again once it
// is on, and is not offered to pick meanwhile. A title that its source no
// longer lists locks nothing.
// CheckOwnPicks refuses what SetOwnPicks refuses, with the same words, and
// writes nothing.
// TestOwnChannelIsSavedWhole has the catalog refuse a change while an own
// channel is made, changed and removed, and checks that the own channels and
// the catalog are as they were each time.
func TestOwnChannelIsSavedWhole(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	kept := OwnChannel{Name: "Films", Number: 701, Profile: "h264-720p", Rate: OwnRate25}
	var err error
	if kept.ID, err = s.AddOwnChannel(ctx, kept, at); err != nil {
		t.Fatal(err)
	}
	renamed := kept
	renamed.Name = "Evening Films"
	for what, change := range map[string]func() error{
		"making one": func() error {
			_, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Mornings", Profile: "h264-720p", Rate: OwnRate25}, at)
			return err
		},
		"changing one": func() error { return s.ChangeOwnChannel(ctx, renamed, at) },
		"removing one": func() error { return s.RemoveOwnChannel(ctx, kept.ID, at) },
	} {
		if _, err := s.db.Exec(`
			CREATE TRIGGER broken_insert BEFORE INSERT ON channels BEGIN SELECT RAISE(ABORT, 'made up'); END;
			CREATE TRIGGER broken_update BEFORE UPDATE ON channels BEGIN SELECT RAISE(ABORT, 'made up'); END`); err != nil {
			t.Fatal(err)
		}
		if err := change(); err == nil || !strings.Contains(err.Error(), "made up") {
			t.Errorf("%s: %v, want the catalog's error", what, err)
		}
		if _, err := s.db.Exec("DROP TRIGGER broken_insert; DROP TRIGGER broken_update"); err != nil {
			t.Fatal(err)
		}
		own, err := s.OwnChannels(ctx)
		if err != nil || len(own) != 1 || own[0].ID != kept.ID || own[0].Name != "Films" {
			t.Errorf("after %s failed, the own channels are %+v, %v", what, own, err)
		}
		if e := entryNamed(t, s, "Films"); e.ChannelID == 0 {
			t.Errorf("after %s failed, the lineup has no Films", what)
		}
	}
	// And each is done whole.
	if err := s.ChangeOwnChannel(ctx, renamed, at); err != nil {
		t.Fatal(err)
	}
	if e := entryNamed(t, s, "Evening Films"); e.ChannelID == 0 {
		t.Error("the lineup does not have the channel's new name")
	}
}

func TestCheckOwnPicksAgreesWithSetOwnPicks(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles, _, _, _ := ownLibrary(t, s)
	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: OwnRate24}, at)
	if err != nil {
		t.Fatal(err)
	}
	many := make([]OwnPick, MaxOwnPicks+1)
	for i := range many {
		many[i] = OwnPick{Kind: PickFilm, TitleID: titles["Quiet Harbour"]}
	}
	for name, tc := range map[string]struct {
		picks []OwnPick
		ok    bool
	}{
		"a film and a series":       {[]OwnPick{{Kind: PickFilm, TitleID: titles["Quiet Harbour"]}, {Kind: PickSeries, TitleID: titles["Coastline"]}}, true},
		"none":                      {nil, true},
		"too many":                  {many, false},
		"a title that is not there": {[]OwnPick{{Kind: PickFilm, TitleID: 999999}}, false},
		"a provider's film":         {[]OwnPick{{Kind: PickFilm, TitleID: titles["Provider Film"]}}, false},
		"a season below 0":          {[]OwnPick{{Kind: PickSeason, TitleID: titles["Coastline"], Season: -1}}, false},
	} {
		checked := s.CheckOwnPicks(ctx, tc.picks)
		var pe, pe2 *PickError
		if tc.ok != (checked == nil) || (!tc.ok && !errors.As(checked, &pe)) {
			t.Errorf("%s: CheckOwnPicks says %v", name, checked)
			continue
		}
		set := s.SetOwnPicks(ctx, id, tc.picks, at)
		if tc.ok != (set == nil) || (!tc.ok && (!errors.As(set, &pe2) || pe.Text != pe2.Text)) {
			t.Errorf("%s: CheckOwnPicks says %v, SetOwnPicks says %v", name, checked, set)
		}
	}
	// Checking writes nothing: the last list that was set is the one kept.
	if err := s.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickFilm, TitleID: titles["Quiet Harbour"]}}, at); err != nil {
		t.Fatal(err)
	}
	_ = s.CheckOwnPicks(ctx, []OwnPick{{Kind: PickSeries, TitleID: titles["Coastline"]}})
	if c, err := s.OwnChannel(ctx, id); err != nil || len(c.Picks) != 1 || c.Picks[0].Kind != PickFilm {
		t.Errorf("after a check: %+v, %v", c.Picks, err)
	}
}

func TestOwnChannelKeepsToSourcesThatAreOn(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles, jellyfin, _, _ := ownLibrary(t, s)
	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: OwnRate24}, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnPicks(ctx, id, []OwnPick{
		{Kind: PickFilm, TitleID: titles["Quiet Harbour"]},
		{Kind: PickFilm, TitleID: titles["Old Reel"]},
		{Kind: PickSeries, TitleID: titles["Coastline"]},
		{Kind: PickFilm, TitleID: titles["Long Field"]},
	}, at); err != nil {
		t.Fatal(err)
	}
	names := func() []string {
		t.Helper()
		items, err := s.OwnItems(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.Name)
		}
		return out
	}
	all := []string{"Quiet Harbour", "Old Reel", "Coastline S1 E1", "Coastline S1 E2", "Coastline S2 E1", "Long Field"}
	if got := names(); !reflect.DeepEqual(got, all) {
		t.Fatalf("items %q, want %q", got, all)
	}

	if err := s.SetSourceEnabled(ctx, jellyfin, false); err != nil {
		t.Fatal(err)
	}
	if got := names(); !reflect.DeepEqual(got, []string{"Old Reel"}) {
		t.Errorf("items with the server turned off %q, want only the folder's film", got)
	}
	if c, err := s.OwnChannel(ctx, id); err != nil || len(c.Picks) != 4 {
		t.Errorf("picks with the server turned off: %+v, %v", c.Picks, err)
	}
	if series, err := s.OwnSeries(ctx, id); err != nil || len(series) != 0 {
		t.Errorf("series to read with the server turned off: %v, %v", series, err)
	}
	if films, err := s.OwnFilmsToRead(ctx, id, 10); err != nil || !reflect.DeepEqual(films, []int64{titles["Old Reel"]}) {
		t.Errorf("films to read with the server turned off: %v, %v", films, err)
	}
	if _, err := s.OwnPlayable(ctx, titles["Long Field"], 0); err == nil {
		t.Error("a film of a server that is turned off is playable")
	}
	shelves, err := s.OwnShelfChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range shelves {
		if c.Source == "den" {
			t.Errorf("a shelf of a server that is turned off is offered: %+v", c)
		}
	}
	if found, err := s.OwnTitleChoices(ctx, "o", 50); err != nil {
		t.Fatal(err)
	} else {
		for _, c := range found {
			if c.Source == "den" {
				t.Errorf("a title of a server that is turned off is offered: %+v", c)
			}
		}
	}
	if _, err := s.OwnSeriesChoice(ctx, titles["Coastline"]); !errors.Is(err, ErrNotFound) {
		t.Errorf("a series of a server that is turned off: %v", err)
	}

	if err := s.SetSourceEnabled(ctx, jellyfin, true); err != nil {
		t.Fatal(err)
	}
	if got := names(); !reflect.DeepEqual(got, all) {
		t.Errorf("items with the server on again %q, want %q", got, all)
	}

	// A locked film locks the channel while its source lists it, and no
	// longer once it has left.
	entry := ownEntry(t, s, id)
	if _, err := s.db.Exec("UPDATE titles SET locked = 1 WHERE id = ?", titles["Long Field"]); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PlayableEntry(ctx, entry); err != nil || !p.Locked {
		t.Errorf("with a locked film: %+v, %v", p, err)
	}
	if _, err := s.db.Exec("UPDATE titles SET missing_since = ? WHERE id = ?", formatTime(at), titles["Long Field"]); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PlayableEntry(ctx, entry); err != nil || p.Locked {
		t.Errorf("with a locked film that has left its library: %+v, %v", p, err)
	}
}

func TestOwnProgrammes(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles, _, _, _ := ownLibrary(t, s)
	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Films", Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	film := titles["Quiet Harbour"]
	hour := func(h int) time.Time { return at.Add(time.Duration(h) * time.Hour) }
	if err := s.AddOwnProgrammes(ctx, id, []OwnProgramme{
		{Start: hour(0), Stop: hour(1), TitleID: film, Name: "a"},
		{Start: hour(1), Stop: hour(2), TitleID: film, Item: 1, Name: "b"},
		{Start: hour(2), Stop: hour(3), TitleID: film, Item: 2, Name: "c"},
	}); err != nil {
		t.Fatal(err)
	}
	// One that overlaps is refused.
	if err := s.AddOwnProgrammes(ctx, id, []OwnProgramme{{Start: hour(2), Stop: hour(4), TitleID: film}}); err == nil {
		t.Error("an overlapping programme was added")
	}
	on, err := s.OwnProgrammes(ctx, id, hour(1).Add(30*time.Minute), hour(1).Add(31*time.Minute))
	if err != nil || len(on) != 1 || on[0].Name != "b" || on[0].Item != 1 || on[0].Length() != time.Hour {
		t.Errorf("on at 1:30: %+v, %v", on, err)
	}
	last, ok, err := s.LastOwnProgramme(ctx, id)
	if !ok || err != nil || last.Name != "c" {
		t.Errorf("last %+v, %v, %v", last, ok, err)
	}
	// New picks at 1:30 keep the programme on, and lay out from its end.
	if err := s.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickFilm, TitleID: film}}, hour(1).Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if last, _, _ = s.LastOwnProgramme(ctx, id); last.Name != "b" {
		t.Errorf("after new picks, the last programme is %q, want b", last.Name)
	}
	// Old ones go, but each channel's last stays.
	if err := s.PruneOwnProgrammes(ctx, hour(5)); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.OwnProgrammes(ctx, id, hour(-1), hour(9)); len(left) != 1 || left[0].Name != "b" {
		t.Errorf("after pruning: %+v", left)
	}
	if err := s.DropOwnProgrammes(ctx, id, hour(0)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.LastOwnProgramme(ctx, id); ok {
		t.Error("programmes left after dropping them all")
	}
}

func TestOwnChannelID(t *testing.T) {
	for ref, want := range map[string]int64{"own:7": 7, "own:0": 0, "own:x": 0, "7": 0, "http://own:7": 0} {
		if got, ok := OwnChannelID(ref); got != want && ok || ok != (want > 0) {
			t.Errorf("OwnChannelID(%q) = %d, %v", ref, got, ok)
		}
	}
}

// The own channels' schedules become the built-in source's guide, which
// devices read as any source's: a film's name and plot, a series' name with
// the episode's season, number and name, and its plot or else the series';
// a new write replaces the old, and films whose details are not read are
// listed to read (D162).
func TestOwnGuide(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles, _, _, _ := ownLibrary(t, s)
	if n, err := s.WriteOwnGuide(ctx, at, at.Add(time.Hour), at); n != 0 || err != nil {
		t.Errorf("with no built-in source: %d, %v", n, err)
	}
	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Films", Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickFilm, TitleID: titles["Quiet Harbour"]},
		{Kind: PickSeason, TitleID: titles["Coastline"], Season: 1}, {Kind: PickFilm, TitleID: titles["Long Field"]}}, at); err != nil {
		t.Fatal(err)
	}
	// Quiet Harbour's details were read; Long Field's were not.
	if got, err := s.OwnFilmsToRead(ctx, id, 10); err != nil || len(got) != 1 || got[0] != titles["Long Field"] {
		t.Errorf("films to read: %v, %v", got, err)
	}
	if err := s.SetMovieDetails(ctx, titles["Quiet Harbour"], TitleDetails{TitleSummary: TitleSummary{Plot: "A harbour, quiet.",
		Genre: "Drama"}}, "mkv", at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSeriesDetails(ctx, titles["Coastline"], TitleDetails{TitleSummary: TitleSummary{Plot: "Waves."}}, []LibraryEpisode{
		{Key: "e1", Season: 1, Number: 1, Name: "Pilot", Duration: 1320, Plot: "The first."},
		{Key: "e2", Season: 1, Number: 2, Name: "Fog", Duration: 1380},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMovieDetails(ctx, titles["Long Field"], TitleDetails{}, "mp4", at); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.OwnFilmsToRead(ctx, id, 10); len(got) != 0 {
		t.Errorf("films to read once both are read: %v", got)
	}
	eps, err := s.Episodes(ctx, titles["Coastline"])
	if err != nil || len(eps) < 2 {
		t.Fatalf("episodes %+v, %v", eps, err)
	}
	min := func(m int) time.Time { return at.Add(time.Duration(m) * time.Minute) }
	if err := s.AddOwnProgrammes(ctx, id, []OwnProgramme{
		{Start: min(0), Stop: min(90), TitleID: titles["Quiet Harbour"], Name: "Quiet Harbour"},
		{Start: min(90), Stop: min(112), TitleID: titles["Coastline"], EpisodeID: eps[0].ID, Item: 1, Name: "Coastline S1 E1"},
		{Start: min(112), Stop: min(135), TitleID: titles["Coastline"], EpisodeID: eps[1].ID, Item: 2, Name: "Coastline S1 E2"},
		{Start: min(135), Stop: min(230), TitleID: titles["Long Field"], Item: 3, Name: "Long Field"},
	}); err != nil {
		t.Fatal(err)
	}
	n, err := s.WriteOwnGuide(ctx, min(-60), min(200), at)
	if err != nil || n != 4 {
		t.Fatalf("written %d, %v", n, err)
	}
	ch, err := s.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.Programmes(ctx, ch.ChannelID, min(-60), min(300))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range list {
		got = append(got, fmt.Sprintf("%s-%s %s|%s|%s|%s", p.Start.Format("15:04"), p.Stop.Format("15:04"), p.Title, p.SubTitle,
			p.Description, p.Category))
	}
	want := []string{
		"12:00-13:30 Quiet Harbour||A harbour, quiet.|Drama",
		"13:30-13:52 Coastline|S1 E1 · Pilot|The first.|",
		"13:52-14:15 Coastline|S1 E2 · Fog|Waves.|",
		"14:15-15:50 Long Field|||",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the guide:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A second write replaces the first; a channel with nothing laid out
	// has nothing in the guide.
	if err := s.DropOwnProgrammes(ctx, id, min(90)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.WriteOwnGuide(ctx, min(-60), min(200), at); err != nil || n != 1 {
		t.Fatalf("written again %d, %v", n, err)
	}
	if list, _ := s.Programmes(ctx, ch.ChannelID, min(-60), min(300)); len(list) != 1 || list[0].Title != "Quiet Harbour" {
		t.Errorf("the guide after the second write: %+v", list)
	}
	// With nothing in its guide, a guide of the household's own still
	// never fills it.
	if err := s.DropOwnProgrammes(ctx, id, min(-60)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.WriteOwnGuide(ctx, min(-60), min(200), at); err != nil || n != 0 {
		t.Fatalf("written with nothing laid out: %d, %v", n, err)
	}
	cands, err := s.MatchCandidates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.ID == ch.ChannelID {
			t.Error("a guide of the household's own may fill a channel of the household's own")
		}
	}
	// What a channel could play is kept with it.
	if v, err := s.OwnLaidWith(ctx, id); v != "" || err != nil {
		t.Errorf("laid with %q, %v before any layout", v, err)
	}
	if err := s.SetOwnLaidWith(ctx, id, "abc"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.OwnLaidWith(ctx, id); v != "abc" {
		t.Errorf("laid with %q, want abc", v)
	}
	if _, err := s.OwnLaidWith(ctx, id+100); !errors.Is(err, ErrNotFound) {
		t.Errorf("a channel that is not there: %v", err)
	}
}

// The built-in source is the household's own channels': a source of the
// configuration file with its name does not take it over, and no move
// takes an own channel's entries away or gives it another channel's
// (D161).
func TestBuiltInSourceKeepsToItself(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	own, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Films", Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	srcID, name, ok, err := s.OwnSourceNamed(ctx)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, err := s.ImportSources(ctx, []source.Settings{{Name: name, Type: source.TypeM3U, URL: "http://provider.example/list.m3u"}})
	if err != nil || len(got) != 1 || got[0].Outcome != NameTaken {
		t.Errorf("importing a source named %s: %+v, %v", name, got, err)
	}
	if id, ok, err := s.OwnSource(ctx); err != nil || !ok || id != srcID {
		t.Errorf("the built-in source after the import: %d, %v, %v", id, ok, err)
	}
	var typ string
	if err := s.db.QueryRow("SELECT type FROM sources WHERE id = ?", srcID).Scan(&typ); err != nil || typ != source.TypeOwn {
		t.Errorf("its type %q, %v", typ, err)
	}

	ids := addSources(t, s, testSource("one", 1, NumbersPlaylist))
	apply(t, s, ids["one"], at, []CatalogChannel{{IdentityKey: "a", Name: "Alpha", StreamURL: "http://one.example/a"}})
	var alpha int64
	if err := s.db.QueryRow("SELECT id FROM channels WHERE source_id = ?", ids["one"]).Scan(&alpha); err != nil {
		t.Fatal(err)
	}
	ch, err := s.OwnChannel(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []ChannelMove{{From: alpha, To: ch.ChannelID}, {From: ch.ChannelID, To: alpha}} {
		if _, err := s.MoveChannels(ctx, []ChannelMove{m}); !errors.Is(err, ErrBadMove) {
			t.Errorf("moving %d to %d: %v, want ErrBadMove", m.From, m.To, err)
		}
	}
}
