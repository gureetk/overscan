// SPDX-License-Identifier: AGPL-3.0-or-later

package device

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// A resume point and a playback report are taken only for a title, an episode
// or a past programme of a source that the account uses, as opening one is
// (D114): for another, they answer 404, as opening it does, so that the
// answers do not tell which numbers are titles.
func TestProgressAndReportsKeepToTheAccountsSources(t *testing.T) {
	h := newHarness(t)
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	films, err := h.store.AddSource(ctx, source.Settings{Name: "one", Type: source.TypeXtream, URL: "http://provider.example",
		Username: "viewer", Password: "fictional"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.ApplyLibrary(ctx, films, store.KindMovie, nil, []store.LibraryTitle{
		{Key: "5001", Name: "The Long Field", Container: "mkv"}}, h.now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.ApplyLibrary(ctx, films, store.KindSeries, nil, []store.LibraryTitle{{Key: "7001", Name: "Coastline"}}, h.now); err != nil {
		t.Fatal(err)
	}
	series, err := h.store.SearchTitles(ctx, "Coastline", 5, store.EverySource)
	if err != nil || len(series) != 1 {
		t.Fatalf("series %+v, %v", series, err)
	}
	if err := h.store.SetSeriesDetails(ctx, series[0].ID, store.TitleDetails{}, []store.LibraryEpisode{
		{Key: "9001", Season: 1, Number: 1, Name: "Rocks", Container: "mp4"}}, h.now); err != nil {
		t.Fatal(err)
	}
	eps, err := h.store.Episodes(ctx, series[0].ID)
	if err != nil || len(eps) != 1 {
		t.Fatalf("episodes %+v, %v", eps, err)
	}
	film, err := h.store.SearchTitles(ctx, "Long", 5, store.EverySource)
	if err != nil || len(film) != 1 {
		t.Fatalf("film %+v, %v", film, err)
	}
	lives, err := h.store.AddSource(ctx, source.Settings{Name: "two", URL: "http://provider.example/two.m3u", MaxConnections: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.ApplyCatalog(ctx, lives, []store.CatalogChannel{
		{IdentityKey: "t1", Name: "Two One", Category: "News", StreamURL: "http://streams.example/t1.ts"}}, h.now); err != nil {
		t.Fatal(err)
	}
	var entry int64
	cs, err := h.store.LineupChannels(ctx, store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Name == "Two One" {
			entry = c.EntryID
		}
	}
	if entry == 0 {
		t.Fatal("the channel is not in the lineup")
	}

	position := 600
	progress := func(path string) int {
		code, _ := h.errorCodeBody("PUT", Prefix+path, token, fmt.Sprintf(`{"position":%d,"duration":6000}`, position))
		return code
	}
	report := func(kind string, id int64) int {
		code, _ := h.errorCodeBody("POST", Prefix+"playback", token, fmt.Sprintf(
			`{"kind":%q,"id":%d,"outcome":"began","link_ms":2300,"moved_ms":5400,"event_ms":-1,"wait_ms":0,"nudged":false,"converted":false,"from":0,"events":""}`,
			kind, id))
		return code
	}
	ask := func() map[string]int {
		return map[string]int{
			"a resume point of a film":     progress(fmt.Sprintf("movies/%d/progress", film[0].ID)),
			"a resume point of an episode": progress(fmt.Sprintf("episodes/%d/progress", eps[0].ID)),
			"a report of a film":           report("movie", film[0].ID),
			"a report of an episode":       report("episode", eps[0].ID),
			"a report of a past programme": report("programme", entry),
		}
	}

	// Every source: all of them are kept.
	for what, code := range ask() {
		if code != http.StatusOK {
			t.Errorf("%s, with every source: %d, want 200", what, code)
		}
	}
	logged := strings.Count(h.logs.String(), "the box began playing a title")
	if logged == 0 {
		t.Fatal("the reports with every source were not logged")
	}
	d, err := h.store.Device(ctx, macA)
	if err != nil {
		t.Fatal(err)
	}
	// The household uses neither source: opening a title answers 404, and so
	// do the others, which write no resume point and no log line.
	if err := h.store.SetAccountSources(ctx, store.HouseholdAccount, store.Sources{Only: true, IDs: []int64{h.srcID}}); err != nil {
		t.Fatal(err)
	}
	position = 700
	for what, code := range ask() {
		if code != http.StatusNotFound {
			t.Errorf("%s, of a source that the account does not use: %d, want 404", what, code)
		}
	}
	if got := strings.Count(h.logs.String(), "the box began playing a title"); got != logged {
		t.Errorf("a refused report was logged: %d lines, was %d", got, logged)
	}
	if got, err := h.store.MovieProgress(ctx, d.ProfileID); err != nil || got[film[0].ID].Position != 600 {
		t.Errorf("a resume point of a refused film was written: %+v, %v", got, err)
	}
	if got, err := h.store.TitleProgress(ctx, d.ProfileID, series[0].ID); err != nil || len(got) != 1 || got[0].Position != 600 {
		t.Errorf("a resume point of a refused episode was written: %+v, %v", got, err)
	}

	// An account on another lineup is told nothing of a past programme of
	// this one, though it uses every source.
	if err := h.store.SetAccountSources(ctx, store.HouseholdAccount, store.EverySource); err != nil {
		t.Fatal(err)
	}
	other, err := h.store.CopyLineup(ctx, store.DefaultLineupID, "Second")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetAccountLineup(ctx, store.HouseholdAccount, other); err != nil {
		t.Fatal(err)
	}
	if code := report("programme", entry); code != http.StatusNotFound {
		t.Errorf("a report of a programme of another lineup: %d, want 404", code)
	}
	if code := report("movie", film[0].ID); code != http.StatusOK {
		t.Errorf("a report of a film, on another lineup: %d, want 200", code)
	}
}
