// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/store"
)

// fakeAheads says what a test sets, and counts the changes it is told of.
type fakeAheads struct {
	now     library.Lookup
	changed int
}

func (f *fakeAheads) Ahead(int64) library.Lookup { return f.now }
func (f *fakeAheads) AheadChanged(int64)         { f.changed++ }

// TestPickAhead picks categories of a portal for players, on the page of its
// categories and through the API, and checks what the admin says of what that
// costs and how far it is (D204).
func TestPickAhead(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	ctx := context.Background()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	aheads := &fakeAheads{}
	ta.UseAheads(aheads)
	form := sourceFormValues(csrf, "name", "one", "type", "stalker", "portal", "http://portal.example/c/", "mac", "00:1A:79:00:00:01")
	if rec := ta.do("POST", "/admin/sources", form, c); rec.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	id, films := ta.sourceID("one"), ta.sourceID("films")
	page := func() string { return ta.do("GET", sourcePath(id), nil, c).Body.String() }
	categories := func() string { return ta.do("GET", sourcePath(id)+"/categories?kind=movies", nil, c).Body.String() }

	// The page reads the names of the categories itself, before any box.
	lists := &namingLists{err: errors.New("the portal answered 503 Service Unavailable")}
	ta.UseLists(lists)
	mustContain(t, "a portal that fails", categories(), "503 Service Unavailable", "No categories yet.")
	lists.err, lists.read = nil, func(kind string) {
		if err := ta.st.ApplyPortalCategories(ctx, id, kind, []store.LibraryCategory{{Key: "vod:1", Name: "Shorts"}, {Key: "vod:2", Name: "Drama"},
			{Key: "vod:3", Name: "News"}}, ta.clock); err != nil {
			t.Error(err)
		}
	}
	mustContain(t, "nothing picked", categories(), "Films for TV apps", "0 of 3 picked</span>", `value="vod:1"> <span class="c-name">Shorts</span>`,
		`<span class="items">Not counted yet</span>`, "Nothing is read until you pick something.")
	categories()
	if lists.asked != 2 {
		t.Errorf("its names were read %d times", lists.asked)
	}
	mustContain(t, "nothing picked, on its page", page(), "until you pick categories for them.</span>", "/categories?kind=movies\">Pick</a>")

	// A box opened Drama, so what it costs is known.
	shelves, err := ta.st.Shelves(ctx, store.KindMovie, store.EverySource)
	if err != nil {
		t.Fatal(err)
	}
	shelf := map[string]int64{}
	for _, sh := range shelves {
		if sh.Portal {
			shelf[sh.Name] = sh.ID
		}
	}
	items := func(first, n int) (out []store.PortalItem) {
		for i := range n {
			out = append(out, store.PortalItem{Kind: store.KindMovie, Title: store.LibraryTitle{Key: fmt.Sprintf("vod:%d", first+i), Name: fmt.Sprintf("Film %d", first+i)}})
		}
		return out
	}
	if err := ta.st.ApplyPortalPage(ctx, shelf["Drama"], 1, items(101, 14), 714, ta.clock); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "with a count", categories(), `<span class="items">714 titles, about 5 minutes</span>`)

	pick := func(kind string, listed, ticked []string) string {
		t.Helper()
		return ta.do("POST", sourcePath(id)+"/categories/ahead", url.Values{"csrf": {csrf}, "kind": {kind}, "listed": listed, "tick": ticked}, c, hx...).Body.String()
	}
	all := []string{"vod:1", "vod:2", "vod:3"}
	mustContain(t, "picked", pick("movies", all, all[:2]), "Saved: TV apps get 2 categories of its films. Overscan starts on what it has not read yet within a minute.",
		"2 of 3 picked: 714 titles, about 5 minutes to read whole", `value="vod:2" checked> <span class="c-name">Drama</span>`,
		`<span class="items">14 of 714 titles read</span>`, `<span class="items">Waiting to be read</span>`, `<span class="items">Not counted yet</span>`)
	if aheads.changed != 1 {
		t.Errorf("told of %d changes", aheads.changed)
	}

	// Shorts is read whole, and the first of Drama's 51 pages.
	read := func(name string, first, total int) {
		t.Helper()
		if err := ta.st.BeginAhead(ctx, shelf[name], ta.clock); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ta.st.ApplyPortalPageAhead(ctx, shelf[name], 1, items(first, min(total, store.PortalPageSize)), total, ta.clock); err != nil {
			t.Fatal(err)
		}
	}
	read("Shorts", 1, 2)
	if _, err := ta.st.FinishAhead(ctx, shelf["Shorts"], ta.clock); err != nil {
		t.Fatal(err)
	}
	read("Drama", 101, 714)
	next := ta.clock.Add(9*time.Minute + 10*time.Second)
	for _, tc := range []struct {
		now  library.Lookup
		says string
		want apiAhead
	}{
		{library.Lookup{}, "16 titles so far, and 1 of 2 categories read whole. About 5 minutes to go.</span>", apiAhead{}},
		{library.Lookup{Paused: true}, "About 5 minutes to go. It waits while someone uses the source.</span>", apiAhead{Paused: true}},
		{library.Lookup{Until: next, Failure: "the portal answered 503 Service Unavailable"},
			"About 5 minutes to go. The portal failed, so Overscan goes on in 10 minutes: the portal answered 503 Service Unavailable</span>",
			apiAhead{Error: "the portal answered 503 Service Unavailable", NextAt: new(string)}},
	} {
		aheads.now = tc.now
		mustContain(t, "its page", page(), tc.says)
		mustContain(t, "the categories", categories(), tc.says)
		if tc.want.NextAt != nil {
			*tc.want.NextAt = next.Format(time.RFC3339)
		}
		tc.want.Categories, tc.want.Whole, tc.want.Titles, tc.want.PagesLeft = 2, 1, 16, 50
		var list struct{ Sources []apiSource }
		if err := json.Unmarshal(ta.apiDo("GET", "sources", "", c).Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, src := range list.Sources {
			if src.ID != id && src.Ahead != nil || src.ID == id && !reflect.DeepEqual(src.Ahead, &tc.want) {
				t.Errorf("%s: ahead %+v, want %+v", src.Name, src.Ahead, tc.want)
			}
		}
	}
	mustContain(t, "sources.txt", ta.bundleFiles(c)["sources.txt"], "Films and series for TV apps (D204)", "1 of 2 categories read whole")
	mustContain(t, "a shelf", ta.do("GET", "/admin/movies?shelf="+itoa(shelf["Drama"]), nil, c).Body.String(),
		"Overscan reads them a page at a time, in the background.")
	mustContain(t, "one read whole", categories(), `<span class="items">2 titles, all read</span>`)

	aheads.now = library.Lookup{Until: ta.clock.Add(time.Hour)}
	if _, err := ta.st.FinishAhead(ctx, shelf["Drama"], ta.clock); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "done", page(), "All 2 categories are read whole: 16 titles. Overscan looks for new ones once a day.</span>")

	// Through the API: what is left out stays as it is.
	path := "sources/" + itoa(id) + "/categories/movies"
	var got apiCategories
	rec := ta.apiDo("PUT", path, `{"ahead": {"vod:1": false, "vod:3": true}}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || len(got.Categories) != 3 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if s, d, n := got.Categories[0], got.Categories[1], got.Categories[2]; s.Ahead || !d.Ahead || !n.Ahead || n.Titles != nil || d.Titles == nil ||
		*d.Titles != 714 || d.Read != 14 || got.OnlyTicked {
		t.Errorf("after the API: %s", rec.Body)
	}
	for _, other := range []string{"sources/" + itoa(id) + "/categories/live", "sources/" + itoa(films) + "/categories/movies"} {
		apiErrorOf(t, ta.apiDo("PUT", other, `{"ahead": {"vod:1": true}}`, c, h...), http.StatusBadRequest, "bad_ahead")
	}
	if rec := ta.do("POST", sourcePath(films)+"/categories/ahead", url.Values{"csrf": {csrf}, "kind": {"movies"}}, c); rec.Code != http.StatusNotFound {
		t.Errorf("an Xtream server's: %d", rec.Code)
	}
	if strings.Contains(ta.do("GET", sourcePath(films)+"/categories?kind=movies", nil, c).Body.String(), "for TV apps") {
		t.Error("the page of an Xtream server's categories picks them for TV apps")
	}
	if _, err := ta.st.PickAhead(ctx, films, store.KindMovie, map[string]bool{"1": true}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an Xtream server's, in the store: %v", err)
	}

	// Of a portal that brings only some, only those can be picked.
	if rec := ta.apiDo("PUT", path, `{"only_ticked": true, "ticked": {"vod:1": false, "vod:2": true, "vod:3": false}}`, c, h...); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	mustContain(t, "only the ticked", categories(), "1 of 1 picked")
	for _, name := range []string{"Drama", "News"} {
		if err := ta.st.SetShelfHidden(ctx, store.KindMovie, "category:"+itoa(shelf[name]), true); err != nil {
			t.Fatal(err)
		}
	}
	mustContain(t, "its shelf hidden", page(), "What you picked is hidden on the Library pages")
	if err := ta.st.SetSourceEnabled(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the source off", page(), ">It goes on once the source is on.</span>")
	mustContain(t, "picked while off", pick("movies", all[:1], all[:1]), "Overscan reads what it has not read yet once one is on.")
	mustContain(t, "none picked", pick("movies", all, nil), "Saved: TV apps get none of its films.")
}

// namingLists reads a portal's categories as a test says.
type namingLists struct {
	Lists
	err   error
	read  func(kind string)
	asked int
}

func (l *namingLists) ReadList(_ context.Context, _ int64, kind string) error {
	l.asked++
	if l.err != nil {
		return l.err
	}
	l.read(kind)
	return nil
}

func (l *namingLists) WantNew(context.Context, string, time.Duration, func(store.Source) bool) (library.State, error) {
	return library.State{}, nil
}
