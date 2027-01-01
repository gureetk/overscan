// SPDX-License-Identifier: AGPL-3.0-or-later

package xtream

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/adapters/stalker"
	"overscan.gureet.ca/internal/adapters/stalker/stalkertest"
	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/upstream"
)

// addPortal adds a fictional Stalker portal to the harness's sources.
func (h *harness) addPortal(p *stalkertest.Portal) int64 {
	h.t.Helper()
	id, err := h.store.AddSource(context.Background(), source.Settings{Name: "portal", Type: source.TypeStalker,
		URL: p.URL + "/stalker_portal/c/", Device: source.Device{MAC: stalkertest.MAC}})
	if err != nil {
		h.t.Fatal(err)
	}
	pool := stalker.NewPool(nil)
	h.out.library.UseStalker(pool)
	h.hub.UseResolver(upstream.New(h.store, pool, slog.New(slog.NewTextHandler(io.Discard, nil))))
	h.hub.SetSources(map[int64]hub.Source{id: {Name: "portal", Resolves: true}})
	return id
}

// categoryNames returns the names of a list of categories, and IDs by name.
func (h *harness) categoryNames(action string) ([]string, map[string]string) {
	h.t.Helper()
	var list []category
	h.api(&list, "action", action)
	var names []string
	ids := map[string]string{}
	for _, c := range list {
		names = append(names, c.Name)
		ids[c.Name] = c.ID
	}
	return names, ids
}

// pick picks categories of a portal for players, by their keys.
func (h *harness) pick(source int64, kind string, keys ...string) {
	h.t.Helper()
	picks := map[string]bool{}
	for _, key := range keys {
		picks[key] = true
	}
	if n, err := h.store.PickAhead(context.Background(), source, kind, picks); err != nil || n != len(keys) {
		h.t.Fatalf("picked %d of %q, %v", n, keys, err)
	}
}

// readPage keeps the first page of a portal's category as reading it ahead
// does, with the titles given, all that it holds.
func (h *harness) readPage(source int64, key string, items ...store.PortalItem) {
	h.t.Helper()
	ctx := context.Background()
	categories, err := h.store.AheadCategories(ctx, source)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, c := range categories {
		if c.Key == key {
			if _, _, err := h.store.ApplyPortalPageAhead(ctx, c.ID, 1, items, len(items), time.Now()); err != nil {
				h.t.Fatal(err)
			}
			if _, err := h.store.FinishAhead(ctx, c.ID, time.Now()); err != nil {
				h.t.Fatal(err)
			}
			return
		}
	}
	h.t.Fatalf("no category %s in %+v", key, categories)
}

// TestPortalLists checks that a player gets the categories of a Stalker
// portal that are picked for players, and no other, without a page of theirs
// being read for it, and the titles once they were read ahead; and that it
// opens and plays them (D204).
func TestPortalLists(t *testing.T) {
	h := newHarness(t)
	p := stalkertest.New(t)
	id := h.addPortal(p)
	h.out.waits.list = 10 * time.Second

	if names, _ := h.categoryNames("get_vod_categories"); !slices.Equal(names, []string{"Drama", "Comedy"}) {
		t.Errorf("with nothing picked, categories of films %q", names)
	}
	h.categoryNames("get_series_categories") // the first to ask
	h.pick(id, store.KindMovie, "vod:1")
	h.pick(id, store.KindSeries, "series:5")
	names, _ := h.categoryNames("get_vod_categories")
	if want := []string{"Drama", "Comedy", "Drama"}; !slices.Equal(names, want) {
		t.Errorf("categories of films %q, want %q", names, want)
	}
	if names, _ := h.categoryNames("get_series_categories"); !slices.Equal(names, []string{"Documentary", "Documentary"}) {
		t.Errorf("categories of series %q", names)
	}
	before, _ := h.titles("get_vod_streams")
	if len(before) != 3 || len(p.Pages()) != 0 {
		t.Errorf("films %q, and %q asked for", before, p.Pages())
	}

	h.readPage(id, "vod:1", store.PortalItem{Kind: store.KindMovie, Title: store.LibraryTitle{Key: "vod:1001", Name: "Example Film 01",
		File: stalker.Play{Cmd: "/media/1001.mpg"}.Ref()}})
	h.readPage(id, "series:5", store.PortalItem{Kind: store.KindSeries, Title: store.LibraryTitle{Key: "series:2001", Name: "Example Coast",
		File: stalker.Opening{Shape: stalker.ShapeModule, ID: "2001"}.Ref()}})
	films, filmIDs := h.titles("get_vod_streams")
	series, seriesIDs := h.titles("get_series")
	if len(films) != 4 || filmIDs["Example Film 01"] == 0 || len(series) != 3 || seriesIDs["Example Coast"] == 0 {
		t.Fatalf("films %q, series %q", films, series)
	}
	// Each is in the portal's own category, and not in the other source's
	// of the same name.
	var list []struct {
		Name     string `json:"name"`
		Category string `json:"category_id"`
	}
	h.api(&list, "action", "get_vod_streams")
	of := map[string]string{}
	for _, f := range list {
		of[f.Name] = f.Category
	}
	if of["Example Film 01"] == "" || of["Example Film 01"] == of["The Long Field"] {
		t.Errorf("categories %v", of)
	}
	h.api(&list, "action", "get_vod_streams", "category_id", of["Example Film 01"])
	if len(list) != 1 || list[0].Name != "Example Film 01" {
		t.Errorf("the portal's Drama: %+v", list)
	}

	film := fmt.Sprint(filmIDs["Example Film 01"])
	var info struct {
		Data struct {
			Category string `json:"category_id"`
		} `json:"movie_data"`
	}
	h.api(&info, "action", "get_vod_info", "vod_id", film)
	if info.Data.Category != of["Example Film 01"] {
		t.Errorf("the film's own category %q", info.Data.Category)
	}
	if resp, body := h.get(path("movie", film+".mp4")); resp.StatusCode != http.StatusOK || body != string(stalkertest.Content("1001")) {
		t.Errorf("playing the film: %s, %d bytes", resp.Status, len(body))
	}
	var show struct {
		Episodes map[string][]struct {
			ID string `json:"id"`
		} `json:"episodes"`
	}
	h.api(&show, "action", "get_series_info", "series_id", fmt.Sprint(seriesIDs["Example Coast"]))
	if len(show.Episodes["1"]) != 3 || len(show.Episodes["2"]) != 2 {
		t.Fatalf("episodes %+v", show.Episodes)
	}
	if resp, body := h.get(path("series", show.Episodes["2"][0].ID+".mp4")); resp.StatusCode != http.StatusOK || !strings.Contains(body, "FILE 2001_2e1 ") {
		t.Errorf("playing an episode: %s", resp.Status)
	}

	// A title in two picked categories is in both, and one that only a
	// category that is not picked lists is in none.
	again := store.PortalItem{Kind: store.KindMovie, Title: store.LibraryTitle{Key: "vod:1001", Name: "Example Film 01",
		File: stalker.Play{Cmd: "/media/1001.mpg"}.Ref()}}
	other := again
	other.Title.Key, other.Title.Name = "vod:1002", "Example Film 02"
	h.pick(id, store.KindMovie, "vod:2")
	h.readPage(id, "vod:2", again, other)
	_, categoryIDs := h.categoryNames("get_vod_categories") // the portal's, which come last
	var both []struct {
		Name       string  `json:"name"`
		Category   string  `json:"category_id"`
		Categories []int64 `json:"category_ids"`
	}
	h.api(&both, "action", "get_vod_streams", "category_id", categoryIDs["Comedy"])
	if len(both) != 2 || len(both[0].Categories) != 2 || both[0].Category != categoryIDs["Comedy"] {
		t.Errorf("a film in two categories: %+v", both)
	}
	if _, err := h.store.PickAhead(context.Background(), id, store.KindMovie, map[string]bool{"vod:2": false}); err != nil {
		t.Fatal(err)
	}
	if films, ids := h.titles("get_vod_streams"); len(films) != 4 || ids["Example Film 02"] != 0 {
		t.Errorf("once Comedy is not picked: %q", films)
	}

	// An account without the source sees none of it.
	if err := h.store.SetAccountSources(context.Background(), store.HouseholdAccount, store.Sources{Only: true, IDs: []int64{h.films(t)}}); err != nil {
		t.Fatal(err)
	}
	names, _ = h.categoryNames("get_vod_categories")
	if films, _ := h.titles("get_vod_streams"); len(names) != 2 || len(films) != 3 {
		t.Errorf("without the portal: categories %q, films %q", names, films)
	}
}

// TestPortalSeriesAmongFilms checks that the series that a portal lists among
// its films are in a category of series, also for a player that asks for the
// series first, and that a category that holds nothing else is none of films.
func TestPortalSeriesAmongFilms(t *testing.T) {
	h := newHarness(t)
	p := stalkertest.New(t)
	p.Series = stalkertest.OnRequest
	id := h.addPortal(p)
	h.out.waits.list = 10 * time.Second
	h.categoryNames("get_vod_categories")
	h.pick(id, store.KindMovie, "vod:1", "vod:2")
	if names, _ := h.categoryNames("get_series_categories"); !slices.Equal(names, []string{"Documentary"}) {
		t.Errorf("before its films are read %q", names)
	}
	coast := store.PortalItem{Kind: store.KindSeries, Title: store.LibraryTitle{Key: "vod:2001", Name: "Example Coast",
		File: stalker.Opening{Shape: stalker.ShapeRequest, Module: stalker.ModuleVOD, ID: "2001"}.Ref()}}
	harbour := coast
	harbour.Title.Key, harbour.Title.Name = "vod:2002", "Example Harbour"
	h.readPage(id, "vod:1", coast)
	h.readPage(id, "vod:2", harbour, store.PortalItem{Kind: store.KindMovie, Title: store.LibraryTitle{Key: "vod:1001", Name: "Example Film 01"}})

	names, ids := h.categoryNames("get_series_categories")
	if !slices.Equal(names, []string{"Documentary", "Drama", "Comedy"}) {
		t.Errorf("categories of series %q", names)
	}
	var list []struct {
		Name     string `json:"name"`
		Category string `json:"category_id"`
	}
	h.api(&list, "action", "get_series", "category_id", ids["Drama"])
	if len(list) != 1 || list[0].Name != "Example Coast" || list[0].Category != ids["Drama"] {
		t.Errorf("the portal's Drama: %+v", list)
	}
	if names, _ := h.categoryNames("get_vod_categories"); !slices.Equal(names, []string{"Drama", "Comedy", "Comedy"}) {
		t.Errorf("categories of films %q", names)
	}
}
