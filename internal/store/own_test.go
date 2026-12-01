// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"reflect"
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
