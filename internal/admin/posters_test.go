// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// fakeLookups says what a test sets.
type fakeLookups struct{ now library.Lookup }

func (f *fakeLookups) Lookup(int64) library.Lookup { return f.now }

// TestPosterLookup turns the lookup of a source's posters on and off, on its
// card and through the API, and checks what the two say of it (D183).
func TestPosterLookup(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary() // four titles without a poster, on the source films
	ctx := context.Background()
	csrf, id := h[1], ta.sourceID("films")
	hx := []string{"HX-Request", "true"}
	lookups := &fakeLookups{}
	ta.UseLookups(lookups)
	path := "sources/" + itoa(id)
	on := func() bool {
		t.Helper()
		src, err := ta.st.Source(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return src.PosterLookup
	}
	get := func(rec interface{ Bytes() []byte }) apiSource {
		t.Helper()
		var src apiSource
		if err := json.Unmarshal(rec.Bytes(), &src); err != nil {
			t.Fatalf("%v: %s", err, rec.Bytes())
		}
		return src
	}

	// Off at first, and only on an Xtream server's card.
	card := func() string { return ta.do("GET", "/admin/sources", nil, c).Body.String() }
	mustContain(t, "off", card(), "<dt>Missing posters</dt>", "Looked up when someone opens a title", "Look them up in the background",
		"about one film or series without a poster every 2 seconds")
	if src := get(ta.apiDo("PATCH", path, `{"poster_lookup": false}`, c, h...).Body); src.PosterLookup || src.Posters != nil || on() {
		t.Errorf("off: %+v", src)
	}

	rec := ta.do("POST", "/admin/sources/"+itoa(id)+"/posters-on", url.Values{"csrf": {csrf}}, c, hx...)
	mustContain(t, "on", rec.Body.String(), "Overscan looks up the missing posters of films from now on, one title at a time.",
		"Looked up in the background", "Stop looking them up", "0 titles asked about, 0 posters found, 4 left.")
	if !on() {
		t.Error("it is still off")
	}

	other, err := ta.st.AddSource(ctx, source.Settings{Name: "one", Type: source.TypeXtream, URL: "http://provider.example", Username: "viewer", Password: "fictional"})
	if err != nil {
		t.Fatal(err)
	}
	rec = ta.do("POST", "/admin/sources/"+itoa(other)+"/posters-on", url.Values{"csrf": {csrf}}, c, hx...)
	mustContain(t, "without a list yet", rec.Body.String(), ">The lookup starts within a minute.</div>")
	if err := ta.st.SetPosterLookup(ctx, other, false); err != nil {
		t.Fatal(err)
	}

	// One asked about, whose details name a poster, and then what it does.
	titles, _, err := ta.st.AdminTitles(ctx, store.KindMovie, nil, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.st.SetMovieDetails(ctx, titles[0].ID, store.TitleDetails{Poster: "http://img.example/1.jpg"}, "", ta.clock); err != nil {
		t.Fatal(err)
	}
	if err := ta.st.SetLookedUp(ctx, titles[0].ID, ta.clock); err != nil {
		t.Fatal(err)
	}
	next := ta.clock.Add(39*time.Minute + 10*time.Second)
	for _, tc := range []struct {
		now  library.Lookup
		says string
		want apiPosters
	}{
		{library.Lookup{}, "1 title asked about, 1 poster found, 3 left.</div>", apiPosters{}},
		{library.Lookup{Paused: true}, "3 left. It waits while someone uses the source.</div>", apiPosters{Paused: true}},
		{library.Lookup{Until: next, Failure: "the server answered 503 Service Unavailable"},
			"3 left. The server failed, so the lookup goes on in 40 minutes: the server answered 503 Service Unavailable</div>",
			apiPosters{Error: "the server answered 503 Service Unavailable", NextAt: new(string)}},
	} {
		lookups.now = tc.now
		mustContain(t, "the card", card(), tc.says)
		if tc.want.NextAt != nil {
			*tc.want.NextAt = next.Format(time.RFC3339)
		}
		tc.want.Asked, tc.want.Found, tc.want.Left = 1, 1, 3
		var list struct{ Sources []apiSource }
		if err := json.Unmarshal(ta.apiDo("GET", "sources", "", c).Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, src := range list.Sources {
			switch {
			case src.ID != id && src.Posters != nil:
				t.Errorf("%s: posters %+v", src.Name, src.Posters)
			case src.ID == id && (!src.PosterLookup || !reflect.DeepEqual(src.Posters, &tc.want)):
				t.Errorf("posters %+v, want %+v", src.Posters, tc.want)
			}
		}
	}
	mustContain(t, "sources.txt", ta.bundleFiles(c)["sources.txt"], "Posters looked up (D183)", "3 left. The server failed")

	// Every title asked about, and the source turned off.
	for _, kind := range []string{store.KindMovie, store.KindSeries} {
		titles, _, err := ta.st.AdminTitles(ctx, kind, nil, "", 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range titles {
			if err := ta.st.SetLookedUp(ctx, title.ID, ta.clock); err != nil {
				t.Fatal(err)
			}
		}
	}
	lookups.now = library.Lookup{Until: ta.clock.Add(5*time.Hour + 50*time.Minute)}
	mustContain(t, "done", card(), "4 titles asked about, 1 poster found, 0 left. It looks for new titles again in 6 hours.</div>")
	if err := ta.st.SetSourceEnabled(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "turned off", card(), ">The lookup goes on once the source is on.</div>")
	if err := ta.st.SetSourceEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}

	rec = ta.do("POST", "/admin/sources/"+itoa(id)+"/posters-off", url.Values{"csrf": {csrf}}, c, hx...)
	mustContain(t, "off again", rec.Body.String(), "Overscan no longer looks up the missing posters of films. Those that it found stay.")
	if on() {
		t.Error("it is still on")
	}

	// The API sets it, for Xtream servers alone, also as one is added.
	if src := get(ta.apiDo("PATCH", path, `{"poster_lookup": true}`, c, h...).Body); !src.PosterLookup || src.Posters == nil || src.Posters.Asked != 4 {
		t.Errorf("on: %+v", src)
	}
	folder, err := ta.st.AddSource(ctx, source.Settings{Name: "two", Type: source.TypeFolder, URL: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	apiErrorOf(t, ta.apiDo("PATCH", "sources/"+itoa(folder), `{"poster_lookup": true}`, c, h...), http.StatusBadRequest, "bad_poster_lookup")
	if src := get(ta.apiDo("PATCH", "sources/"+itoa(folder), `{"poster_lookup": false}`, c, h...).Body); src.PosterLookup {
		t.Errorf("a folder: %+v", src)
	}
	if rec := ta.do("POST", "/admin/sources/"+itoa(folder)+"/posters-on", url.Values{"csrf": {csrf}}, c, hx...); rec.Code != http.StatusBadRequest {
		t.Errorf("a folder's: status %d", rec.Code)
	}
	if err := ta.st.SetPosterLookup(ctx, folder, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a folder's, in the store: %v", err)
	}
}
