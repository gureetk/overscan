// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// withLibrary gives the test admin the lineup of withLineup, and films and
// series on an Xtream source, films, in Drama and Comedy, and signs in.
func (ta *testAdmin) withLibrary() (*http.Cookie, []string) {
	ta.t.Helper()
	c, h := ta.withLineup()
	ctx := context.Background()
	src, err := ta.st.AddSource(ctx, source.Settings{Name: "films", Type: source.TypeXtream, URL: "http://provider.example:8080",
		Username: "viewer", Password: "fictional"})
	if err != nil {
		ta.t.Fatal(err)
	}
	at := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	if _, err := ta.st.ApplyLibrary(ctx, src, store.KindMovie, []store.LibraryCategory{{Key: "1", Name: "Drama"}, {Key: "2", Name: "Comedy"}},
		[]store.LibraryTitle{
			{Key: "11", Category: "1", Name: "The Long Field", Year: 2024},
			{Key: "12", Category: "1", Name: "Quiet Harbour"},
			{Key: "13", Category: "2", Name: "Paper Lanterns", Year: 2019},
		}, at); err != nil {
		ta.t.Fatal(err)
	}
	if _, err := ta.st.ApplyLibrary(ctx, src, store.KindSeries, []store.LibraryCategory{{Key: "5", Name: "Nature"}},
		[]store.LibraryTitle{{Key: "51", Category: "5", Name: "Coastline"}}, at); err != nil {
		ta.t.Fatal(err)
	}
	return c, h
}

// shelfIDs returns the films' shelves by their sources' names.
func (ta *testAdmin) shelfIDs(kind string) map[string]int64 {
	ta.t.Helper()
	shelves, err := ta.st.LibraryShelves(context.Background(), kind)
	if err != nil {
		ta.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sh := range shelves {
		out[sh.Own] = sh.ID
	}
	return out
}

// titleIDs returns the films, or the series, by their names.
func (ta *testAdmin) titleIDs(kind string) map[string]int64 {
	ta.t.Helper()
	titles, _, err := ta.st.AdminTitles(context.Background(), store.TitleQuery{Kind: kind}, 0, 100)
	if err != nil {
		ta.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, ti := range titles {
		out[ti.Name] = ti.ID
	}
	return out
}

// deviceShelves returns the names of the films' shelves that devices see.
func (ta *testAdmin) deviceShelves() []string {
	ta.t.Helper()
	shelves, err := ta.st.Shelves(context.Background(), store.KindMovie, store.EverySource)
	if err != nil {
		ta.t.Fatal(err)
	}
	var out []string
	for _, sh := range shelves {
		out = append(out, sh.Name)
	}
	return out
}

// TestLibraryPages shows the films and the series by their posters, with
// their shelves at the side, saves a shelf's settings, and hides and shows
// ticked titles (D79, D192).
func TestLibraryPages(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	drama, byName := ta.shelfIDs(store.KindMovie)["Drama"], ta.titleIDs(store.KindMovie)

	page := ta.do("GET", "/admin/movies", nil, c).Body.String()
	mustContain(t, "the films", page, `<h1 id="titles-title">All films</h1>`, "<title>All films · Library – Overscan</title>",
		`<a href="/admin/movies" aria-current="page">Library</a>`,
		`<a href="/admin/movies" aria-current="page"><span class="side-name">All films</span><span class="aside">3</span></a>`,
		fmt.Sprintf(`<li data-name="Drama"><a href="/admin/movies?shelf=%d"><span class="side-name">Drama</span><span class="aside">2</span></a></li>`, drama),
		`<a href="/admin/series"><span class="side-name">All series</span><span class="aside">1</span></a>`,
		`<a href="/admin/library?show=no_poster">No poster<span class="aside">4</span></a>`,
		`<span class="po-name">The Long Field</span>`, "<span>2024</span>", "Paper Lanterns", "1–3 of 3")
	mustNotContain(t, "the films", page, ">Hidden<", "Coastline")

	// A shelf, and its settings.
	back := url.Values{"shelf": {itoa(drama)}}.Encode()
	page = ta.do("GET", "/admin/movies?"+back, nil, c).Body.String()
	mustContain(t, "a shelf", page, `<h1 id="titles-title">Drama</h1>`, "Shelf settings", "Quiet Harbour", "1–2 of 2", `<div id="title-panel"></div>`)
	mustNotContain(t, "a shelf", page, "Paper Lanterns")
	settings := fmt.Sprintf("/admin/movies/shelves/%d/settings", drama)
	for path, header := range map[string][]string{settings + "?" + back: hx, "/admin/movies?" + back + "&settings=1": nil} {
		mustContain(t, "its settings at "+path, ta.do("GET", path, nil, c, header...).Body.String(), "Settings of Drama", "2 films. From films.",
			`action="`+settings+`"`, `value="Drama" placeholder="Drama"`, `<option value="as_needed" selected>As films and series say: as needed</option>`,
			`name="shown" value="1" checked>`, `name="locked" value="1">`)
	}
	rec := ta.do("POST", settings, lineupForm(csrf, back, "name", "Serious Films", "transcode", "as_needed"), c, hx...)
	mustContain(t, "hidden and renamed", rec.Body.String(), "Saved Serious Films.", `<h1 id="titles-title">Serious Films</h1>`,
		"This shelf is hidden from TVs, with everything on it.", `class="is-hidden"`)
	if got := ta.deviceShelves(); !slices.Equal(got, []string{"Comedy"}) {
		t.Errorf("devices' shelves %q", got)
	}
	mustContain(t, "its settings", ta.do("GET", settings+"?"+back, nil, c, hx...).Body.String(), "Leave it empty for its sources' name, Drama.")
	rec = ta.do("POST", settings, lineupForm(csrf, back, "name", "", "transcode", "as_needed", "shown", "1"), c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/movies?"+back {
		t.Errorf("without htmx: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := ta.deviceShelves(); !slices.Equal(got, []string{"Drama", "Comedy"}) {
		t.Errorf("devices' shelves %q", got)
	}
	rec = ta.do("POST", settings, lineupForm(csrf, back, "name", "tab\there", "transcode", "as_needed", "shown", "1"), c, hx...)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a bad name: status %d", rec.Code)
	}
	mustContain(t, "a bad name", rec.Body.String(), "A shelf&#39;s name is 1 to 100 characters.")
	for path, form := range map[string]url.Values{"/admin/movies/shelves/99999/settings": lineupForm(csrf, "", "transcode", "as_needed"),
		fmt.Sprintf("/admin/movies/shelves/%d/sort", drama): lineupForm(csrf, "")} {
		if rec := ta.do("POST", path, form, c, hx...); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d", path, rec.Code)
		}
	}
	if rec := ta.do("GET", "/admin/movies/shelves/99999/settings", nil, c, hx...); rec.Code != http.StatusNotFound {
		t.Errorf("the settings of no shelf: status %d", rec.Code)
	}
	if rec := ta.do("POST", settings, lineupForm("wrong", ""), c, hx...); rec.Code != http.StatusForbidden {
		t.Errorf("without the CSRF token: status %d", rec.Code)
	}
	mustContain(t, "a shelf that went", ta.do("GET", "/admin/movies?shelf=99999", nil, c).Body.String(), "That shelf is no longer there.", "All films</h1>")

	// Titles hidden and shown again.
	form := lineupForm(csrf, back, "action", "hide", "ids", itoa(byName["Quiet Harbour"]))
	rec = ta.do("POST", "/admin/movies/titles", form, c, hx...)
	mustContain(t, "a title hidden", rec.Body.String(), "Hid Quiet Harbour from TVs.", `Hidden</span>`,
		`<a href="/admin/library?show=hidden">Hidden<span class="aside">1</span></a>`)
	form = lineupForm(csrf, back, "action", "show", "ids", itoa(byName["Quiet Harbour"]))
	form.Add("ids", itoa(byName["The Long Field"]))
	mustContain(t, "titles shown", ta.do("POST", "/admin/movies/titles", form, c, hx...).Body.String(), "Showed 2 films again.")
	for _, bad := range []url.Values{lineupForm(csrf, "", "action", "lose", "ids", "1"), lineupForm(csrf, "", "action", "hide"),
		lineupForm(csrf, "", "action", "hide", "ids", "x")} {
		if rec := ta.do("POST", "/admin/movies/titles", bad, c, hx...); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: status %d", bad, rec.Code)
		}
	}

	// Search, orders, and the series.
	mustContain(t, "found", ta.do("GET", "/admin/movies?q=lantern", nil, c).Body.String(), "Paper Lanterns", "1–1 of 1")
	mustContain(t, "not found", ta.do("GET", "/admin/movies?q=zebra", nil, c).Body.String(), "Nothing here has “zebra” in its name.")
	page = ta.do("GET", "/admin/movies?order=year", nil, c).Body.String()
	inOrder(t, "by year", page, "The Long Field</span>", "Paper Lanterns</span>", "Quiet Harbour</span>")
	mustContain(t, "by year", page, `<option value="year" selected>By year</option>`)
	inOrder(t, "by name", ta.do("GET", "/admin/movies?order=name", nil, c).Body.String(), "Paper Lanterns</span>", "Quiet Harbour</span>", "The Long Field</span>")
	mustContain(t, "the series", ta.do("GET", "/admin/series", nil, c).Body.String(), `<h1 id="titles-title">All series</h1>`, "Coastline",
		`<a href="/admin/series" aria-current="page"><span class="side-name">All series</span>`)
	page = ta.do("GET", "/admin/lineup", nil, c).Body.String()
	mustContain(t, "the Channels page", page, `<h1 id="channels-title">All channels</h1>`, "<title>Channels – Overscan</title>")
}

// inOrder checks that a page holds texts in an order.
func inOrder(t *testing.T, what, page string, texts ...string) {
	t.Helper()
	at := 0
	for _, text := range texts {
		i := strings.Index(page[at:], text)
		if i < 0 {
			t.Errorf("%s: no %q after what comes before it", what, text)
			return
		}
		at += i + len(text)
	}
}

// TestLibraryShelvesPage puts the shelves in order on their page (D79,
// D192).
func TestLibraryShelvesPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ids := ta.shelfIDs(store.KindMovie)
	drama, comedy := ids["Drama"], ids["Comedy"]
	page := ta.do("GET", "/admin/movies/shelves", nil, c).Body.String()
	mustContain(t, "the shelves", page, "<h1>Shelves</h1>", `<a href="/admin/movies/shelves" aria-current="page">Films <span class="count quiet">2</span></a>`,
		`<a href="/admin/series/shelves">Series <span class="count quiet">1</span></a>`,
		`<a class="side-add" href="/admin/movies/shelves" aria-current="page">Arrange shelves</a>`,
		fmt.Sprintf(`<a class="entry-link" href="/admin/movies?shelf=%d">Drama</a>`, drama), `value="2" aria-label="Place of Comedy"`)
	mustNotContain(t, "the shelves", page, "Back to the sources' order", "Move Drama up", "Move Comedy down")
	inOrder(t, "the shelves", page, "Place of Drama", "Place of Comedy")

	rec := ta.do("POST", fmt.Sprintf("/admin/movies/shelves/%d/up", comedy), lineupForm(csrf, ""), c, hx...)
	mustContain(t, "moved up", rec.Body.String(), "Comedy is number 1 now.", "Back to the sources' order")
	if got := ta.deviceShelves(); !slices.Equal(got, []string{"Comedy", "Drama"}) {
		t.Errorf("devices' shelves %q", got)
	}
	rec = ta.do("POST", fmt.Sprintf("/admin/movies/shelves/%d/place", comedy), lineupForm(csrf, "", "place", "9"), c, hx...)
	mustContain(t, "put at a place", rec.Body.String(), "Comedy is number 2 now.")
	rec = ta.do("POST", fmt.Sprintf("/admin/movies/shelves/%d/down", drama), lineupForm(csrf, ""), c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/movies/shelves" {
		t.Errorf("without htmx: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := ta.deviceShelves(); !slices.Equal(got, []string{"Comedy", "Drama"}) {
		t.Errorf("devices' shelves %q", got)
	}
	rec = ta.do("POST", "/admin/movies/order/reset", lineupForm(csrf, ""), c, hx...)
	mustContain(t, "reset", rec.Body.String(), "The shelves are in their sources&#39; order again.")
	for path, want := range map[string]int{fmt.Sprintf("/admin/movies/shelves/%d/place", comedy): http.StatusBadRequest,
		"/admin/movies/shelves/99999/up": http.StatusNotFound} {
		if rec := ta.do("POST", path, lineupForm(csrf, "", "place", "0"), c, hx...); rec.Code != want {
			t.Errorf("%s: status %d", path, rec.Code)
		}
	}
	mustContain(t, "the series' shelves", ta.do("GET", "/admin/series/shelves", nil, c).Body.String(), "Nature", "films")
}

// TestLibraryLists shows what to sort out of the films and the series
// together, and what came lately (D192).
func TestLibraryLists(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	ctx := context.Background()
	src := ta.sourceID("films")
	now := ta.clock
	if _, err := ta.st.ApplyLibrary(ctx, src, store.KindMovie, []store.LibraryCategory{{Key: "1", Name: "Drama"}}, []store.LibraryTitle{
		{Key: "11", Category: "1", Name: "The Long Field", Poster: "http://pictures.example/field.jpg", AddedAt: now.Add(-24 * time.Hour)},
		{Key: "12", Category: "1", Name: "Quiet Harbour", Poster: "http://pictures.example/harbour.jpg", AddedAt: now.Add(-90 * 24 * time.Hour)},
		{Key: "13", Category: "1", Name: "Paper Lanterns", AddedAt: now.Add(-60 * 24 * time.Hour)}}, now); err != nil {
		t.Fatal(err)
	}
	films, series := ta.titleIDs(store.KindMovie), ta.titleIDs(store.KindSeries)
	if _, err := ta.st.SetTitlesHidden(ctx, []int64{films["Quiet Harbour"], series["Coastline"]}, true); err != nil {
		t.Fatal(err)
	}

	page := ta.do("GET", "/admin/library?show=no_poster", nil, c).Body.String()
	mustContain(t, "no poster", page, `<h1 id="titles-title">No poster</h1>`, "Paper Lanterns", "Coastline", "<span>Film</span>", "<span>Series</span>",
		`<a href="/admin/library?show=no_poster" aria-current="page">No poster<span class="aside">2</span></a>`, `action="/admin/library/titles"`,
		`href="/admin/settings/details"`)
	mustNotContain(t, "no poster", page, "The Long Field")
	page = ta.do("GET", "/admin/library?show=hidden", nil, c).Body.String()
	mustContain(t, "hidden", page, `<h1 id="titles-title">Hidden</h1>`, "Quiet Harbour", "Coastline", "TVs show none of these")
	mustNotContain(t, "hidden", page, "Paper Lanterns")
	page = ta.do("GET", "/admin/movies?show=recent", nil, c).Body.String()
	mustContain(t, "lately", page, "Films added lately</h1>", "The Long Field",
		`<a href="/admin/movies?show=recent" aria-current="page"><span class="side-name">Added lately</span><span class="aside">1</span></a>`,
		fmt.Sprintf(`<img class="poster" src="/admin/library/posters/%d/`, films["The Long Field"]))
	mustNotContain(t, "lately", page, "Paper Lanterns")
	inOrder(t, "the newest first", ta.do("GET", "/admin/movies", nil, c).Body.String(), "The Long Field</span>", "Paper Lanterns</span>", "Quiet Harbour</span>")
	rec := ta.do("GET", "/admin/library", nil, c)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/movies" {
		t.Errorf("no list: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	// A change from a list of both says titles, and comes back to it.
	form := lineupForm(h[1], "show=hidden", "action", "show", "ids", itoa(films["Quiet Harbour"]))
	form.Add("ids", itoa(series["Coastline"]))
	mustContain(t, "shown again", ta.do("POST", "/admin/library/titles", form, c, "HX-Request", "true").Body.String(), "Showed 2 titles again.",
		"Nothing is hidden.")

	// The API gives the lists and the orders too.
	for query, want := range map[string]string{"": "Paper Lanterns, Quiet Harbour, The Long Field", "?order=added": "The Long Field, Paper Lanterns, Quiet Harbour",
		"?show=recent": "The Long Field", "?show=no_poster": "Paper Lanterns", "?show=hidden": ""} {
		var list struct{ Titles []apiTitle }
		rec := ta.apiDo("GET", "library/movies/titles"+query, "", c)
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
		var got []string
		for _, ti := range list.Titles {
			got = append(got, ti.Name)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("titles%s: %q, want %q", query, got, want)
		}
	}
	apiErrorOf(t, ta.apiDo("GET", "library/movies/titles?show=lost", "", c), http.StatusBadRequest, "bad_query")
	apiErrorOf(t, ta.apiDo("GET", "library/movies/titles?order=size", "", c), http.StatusBadRequest, "bad_query")
}

// TestLibraryTitlePanel opens a title beside the posters: what it is, where
// its poster comes from, who watched it, and what can be set (D192).
func TestLibraryTitlePanel(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	lists := &fakeLists{}
	ta.UseLists(lists)
	films, series := ta.titleIDs(store.KindMovie), ta.titleIDs(store.KindSeries)
	field, coast := films["The Long Field"], series["Coastline"]
	if err := ta.st.SetMovieDetails(ctx, field, store.TitleDetails{TitleSummary: store.TitleSummary{Plot: "A farmer's son finds a map."}, Duration: 6720}, "", ta.clock); err != nil {
		t.Fatal(err)
	}
	if err := ta.st.SetSeriesDetails(ctx, coast, store.TitleDetails{}, []store.LibraryEpisode{{Key: "1", Season: 1, Number: 1}, {Key: "2", Season: 1, Number: 2},
		{Key: "3", Season: 2, Number: 1}}, ta.clock); err != nil {
		t.Fatal(err)
	}
	accounts, err := ta.st.Accounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := ta.st.Profiles(ctx, accounts[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ta.st.AddProfile(ctx, accounts[0].ID, "Alex")
	if err != nil {
		t.Fatal(err)
	}
	episodes, err := ta.st.Episodes(ctx, coast)
	if err != nil {
		t.Fatal(err)
	}
	for profile, p := range map[int64]store.Progress{
		profiles[0].ID: {TitleID: field, Finished: true, Duration: 6720, WatchedAt: ta.clock.Add(-time.Hour)},
		second.ID:      {TitleID: field, Position: 2400, Duration: 6720, WatchedAt: ta.clock.Add(-2 * time.Hour)}} {
		if err := ta.st.SetProgress(ctx, profile, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := ta.st.SetProgress(ctx, second.ID, store.Progress{TitleID: coast, EpisodeID: episodes[2].ID, Position: 600, WatchedAt: ta.clock}); err != nil {
		t.Fatal(err)
	}

	path := "/admin/movies/titles/" + itoa(field)
	panel := ta.do("GET", path, nil, c, hx...).Body.String()
	mustContain(t, "a film's panel", panel, `<h2 id="panel-title">The Long Field</h2>`, "2024, 1 h 52 min", "A farmer&#39;s son finds a map.", ">Drama</a>",
		">films</a>", "No PIN needed", "As its shelf says: as needed", "<span>"+profiles[0].Name+" in "+accounts[0].Name+", to the end</span><span>Alex in "+accounts[0].Name+", the first 40 min</span>",
		`<span class="line-text">None</span>`, "Hide it")
	mustNotContain(t, "a film's panel", panel, "<html", "Put it on a channel", "Make a channel with it") // an Xtream server's does not play there
	if !slices.Equal(lists.opened, []int64{field}) {
		t.Errorf("asked its source about %v", lists.opened)
	}
	mustContain(t, "a series' panel", ta.do("GET", "/admin/series/titles/"+itoa(coast), nil, c, hx...).Body.String(), "2 seasons, 3 episodes",
		"Alex in "+accounts[0].Name+", season 2 episode 1, the first 10 min", ">Nature</a>")
	page := ta.do("GET", "/admin/movies?title="+itoa(field), nil, c).Body.String()
	mustContain(t, "the page with it open", page, fmt.Sprintf(`<li id="title-%d" class="open">`, field), `<h2 id="panel-title">The Long Field</h2>`)
	mustContain(t, "a title that went", ta.do("GET", "/admin/movies?title=99999", nil, c).Body.String(), "That title is no longer there.")
	if rec := ta.do("GET", "/admin/movies/titles/99999", nil, c, hx...); rec.Code != http.StatusNotFound {
		t.Errorf("no such title: status %d", rec.Code)
	}

	// What the panel changes, it says itself, and stays open.
	back := "title=" + itoa(field)
	page = ta.do("POST", "/admin/movies/titles", lineupForm(csrf, back, "action", "lock", "ids", itoa(field)), c, hx...).Body.String()
	mustContain(t, "locked", page, `<div class="drawer-part"><p class="alert notice" role="status">Locked The Long Field. It needs the PIN to play.</p></div>`,
		"Locked, once there is a PIN", `value="unlock" class="quiet small">Unlock</button>`)
	if strings.Count(page, "Locked The Long Field") != 1 {
		t.Error("the page says it too")
	}
	page = ta.do("POST", "/admin/movies/titles", lineupForm(csrf, back, "action", "hide", "ids", itoa(field)), c, hx...).Body.String()
	mustContain(t, "hidden", page, "Hid The Long Field from TVs.", "Hidden from TVs", "Show it again")
	rec := ta.do("POST", "/admin/movies/titles", lineupForm(csrf, back, "action", "unlock", "ids", itoa(field)), c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/movies?title="+itoa(field) {
		t.Errorf("without htmx: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
}

// TestLibraryPosters serves the posters of hidden titles too, to a session
// (D192).
func TestLibraryPosters(t *testing.T) {
	ta := newTestAdmin(t)
	c, _ := ta.withLibrary()
	path := "/admin/library/posters/1/0123456789abcdef01234567"
	if rec := ta.do("GET", path, nil, c); rec.Code != http.StatusNotFound {
		t.Errorf("without the pictures: status %d", rec.Code)
	}
	ta.UseTitlePosters(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.PathValue("id"), " ", r.PathValue("key"))
	})
	if got := ta.do("GET", path, nil, c).Body.String(); got != "1 0123456789abcdef01234567" {
		t.Errorf("a poster: %q", got)
	}
	if rec := ta.do("GET", path, nil, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("without a session: status %d", rec.Code)
	}
}

// TestLibraryReads asks for the sources' films and series as a device does,
// and says so while the first read goes on (D192).
func TestLibraryReads(t *testing.T) {
	ta := newTestAdmin(t)
	c, _ := ta.withLineup()
	lists := &fakeLists{state: library.State{Sources: 1, Loading: true}}
	ta.UseLists(lists)
	page := ta.do("GET", "/admin/movies", nil, c).Body.String()
	mustContain(t, "while it reads", page, "Overscan is reading the films of your sources.", `hx-get="/admin/movies" hx-trigger="every 3s"`)
	if !slices.Equal(lists.wanted, []string{store.KindSeries, store.KindMovie}) {
		t.Errorf("asked for %q", lists.wanted)
	}
	lists.state = library.State{Sources: 1, Error: "the server did not answer"}
	page = ta.do("GET", "/admin/series", nil, c).Body.String()
	mustContain(t, "after it failed", page, "Overscan could not read any series: the server did not answer.")
	mustNotContain(t, "after it failed", page, "every 3s")
	lists.state = library.State{}
	mustContain(t, "with no source that has any", ta.do("GET", "/admin/movies", nil, c).Body.String(), "No films yet.",
		`<a class="button" href="/admin/sources/new">Add a source</a>`)
}

// TestLibraryAPI does in the API what the Library pages do.
func TestLibraryAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	ids := ta.shelfIDs(store.KindMovie)

	var shelves struct{ Shelves []apiShelf }
	rec := ta.apiDo("GET", "library/movies/shelves", "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &shelves); err != nil || len(shelves.Shelves) != 2 ||
		shelves.Shelves[0].Name != "Drama" || shelves.Shelves[0].Titles != 2 || shelves.Shelves[0].Sources[0] != "films" {
		t.Fatalf("shelves: status %d, %s", rec.Code, rec.Body)
	}
	var sh apiShelf
	rec = ta.apiDo("PATCH", fmt.Sprintf("library/movies/shelves/%d", ids["Comedy"]), `{"hidden": true, "name": "Laughs"}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &sh); err != nil || !sh.Hidden || sh.Name != "Laughs" || sh.Own != "Comedy" {
		t.Errorf("changed: status %d, %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", fmt.Sprintf("library/movies/shelves/%d", ids["Comedy"]), `{"hidden": false, "name": null}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &sh); err != nil || sh.Hidden || sh.Name != "Comedy" {
		t.Errorf("changed back: status %d, %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PUT", "library/movies/order", fmt.Sprintf(`{"shelves": [%d]}`, ids["Comedy"]), c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &shelves); err != nil || shelves.Shelves[0].Name != "Comedy" || !shelves.Shelves[0].Placed {
		t.Errorf("ordered: status %d, %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("DELETE", "library/movies/order", "", c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &shelves); err != nil || shelves.Shelves[0].Name != "Drama" || shelves.Shelves[0].Placed {
		t.Errorf("order reset: status %d, %s", rec.Code, rec.Body)
	}

	var titles struct {
		Total  int
		Titles []apiTitle
	}
	rec = ta.apiDo("GET", fmt.Sprintf("library/movies/titles?shelf=%d&limit=1&offset=1", ids["Drama"]), "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &titles); err != nil || titles.Total != 2 || len(titles.Titles) != 1 ||
		titles.Titles[0].Name != "The Long Field" || titles.Titles[0].Source != "films" || titles.Titles[0].Shelf != "Drama" {
		t.Fatalf("titles: status %d, %s", rec.Code, rec.Body)
	}
	var ti apiTitle
	rec = ta.apiDo("PATCH", fmt.Sprintf("library/titles/%d", titles.Titles[0].ID), `{"hidden": true}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &ti); err != nil || !ti.Hidden || ti.Name != "The Long Field" {
		t.Errorf("hidden: status %d, %s", rec.Code, rec.Body)
	}
	if found, _ := ta.st.SearchTitles(context.Background(), "long", 5, store.EverySource); len(found) != 0 {
		t.Errorf("devices find a hidden title: %+v", found)
	}

	for _, bad := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"GET", "library/films/shelves", "", http.StatusNotFound, "not_found"},
		{"PATCH", "library/movies/shelves/99999", `{"hidden": true}`, http.StatusNotFound, "not_found"},
		{"PATCH", fmt.Sprintf("library/movies/shelves/%d", ids["Drama"]), `{"hidden": "yes"}`, http.StatusBadRequest, "bad_json"},
		{"PATCH", fmt.Sprintf("library/movies/shelves/%d", ids["Drama"]), `{"locked": "yes"}`, http.StatusBadRequest, "bad_json"},
		{"PATCH", fmt.Sprintf("library/movies/shelves/%d", ids["Drama"]), `{"pinned": true}`, http.StatusBadRequest, "bad_json"},
		{"PATCH", fmt.Sprintf("library/movies/shelves/%d", ids["Drama"]), `{"name": "a\u0007"}`, http.StatusBadRequest, "bad_name"},
		{"PUT", "library/movies/order", fmt.Sprintf(`{"shelves": [%d, %d]}`, ids["Drama"], ids["Drama"]), http.StatusBadRequest, "bad_shelves"},
		{"PUT", "library/movies/order", `{"shelves": [99999]}`, http.StatusBadRequest, "bad_shelves"},
		{"GET", "library/movies/titles?shelf=x", "", http.StatusBadRequest, "bad_query"},
		{"GET", "library/movies/titles?limit=0", "", http.StatusBadRequest, "bad_query"},
		{"GET", "library/movies/titles?shelf=99999", "", http.StatusNotFound, "not_found"},
		{"PATCH", "library/titles/99999", `{"hidden": true}`, http.StatusNotFound, "not_found"},
		{"PATCH", fmt.Sprintf("library/titles/%d", titles.Titles[0].ID), `{}`, http.StatusBadRequest, "bad_json"},
	} {
		var header []string
		if bad.method != "GET" {
			header = h
		}
		apiErrorOf(t, ta.apiDo(bad.method, bad.path, bad.body, c, header...), bad.status, bad.code)
	}
}

// TestLibraryLocks locks shelves and titles from the Library and the API
// (D85), and sets what marks for adults do (D86).
func TestLibraryLocks(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	ids := ta.shelfIDs(store.KindMovie)
	drama := ids["Drama"]
	back := url.Values{"shelf": {fmt.Sprint(drama)}}.Encode()

	ofDrama := fmt.Sprintf("/admin/movies/shelves/%d/settings", drama)
	rec := ta.do("POST", ofDrama, lineupForm(csrf, back, "name", "Drama", "transcode", "as_needed", "shown", "1", "locked", "1"), c, hx...)
	mustContain(t, "a shelf locked", rec.Body.String(), "Saved Drama.", `<span title="It needs the PIN, as its shelf does">`,
		"One lock does nothing until there is a PIN.")
	if shelves, _ := ta.st.Shelves(ctx, store.KindMovie, store.EverySource); !shelves[0].Locked {
		t.Errorf("devices' shelves %+v", shelves)
	}
	byName := ta.titleIDs(store.KindMovie)
	rec = ta.do("POST", "/admin/movies/titles", lineupForm(csrf, back, "action", "lock", "ids", fmt.Sprint(byName["Paper Lanterns"])), c, hx...)
	mustContain(t, "a title locked", rec.Body.String(), "Locked Paper Lanterns. It needs the PIN to play.",
		"2 locks do nothing until there is a PIN.")
	rec = ta.do("POST", ofDrama, lineupForm(csrf, back, "name", "Drama", "transcode", "as_needed", "shown", "1"), c, hx...)
	mustContain(t, "a shelf unlocked", rec.Body.String(), "Saved Drama.", "One lock does nothing until there is a PIN.")
	mustNotContain(t, "a shelf unlocked", rec.Body.String(), "as its shelf does")
	page := ta.do("GET", "/admin/settings/parental", nil, c).Body.String()
	mustContain(t, "the settings", page, "Without a PIN, the 1 lock you have set does nothing.", "What a source marks for adults",
		`<option value="lock" selected>Is locked</option>`)

	// The API.
	var sh apiShelf
	rec = ta.apiDo("PATCH", fmt.Sprintf("library/movies/shelves/%d", drama), `{"locked": true}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &sh); err != nil || !sh.Locked {
		t.Errorf("shelf locked: status %d, %s", rec.Code, rec.Body)
	}
	var ti apiTitle
	rec = ta.apiDo("PATCH", fmt.Sprintf("library/titles/%d", byName["Paper Lanterns"]), `{"locked": false}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &ti); err != nil || ti.Locked || ti.Adult || ti.PIN {
		t.Errorf("title unlocked: status %d, %s", rec.Code, rec.Body)
	}
	var list struct{ Titles []apiTitle }
	rec = ta.apiDo("GET", fmt.Sprintf("library/movies/titles?shelf=%d", drama), "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Titles) != 2 || list.Titles[0].Locked ||
		!list.Titles[0].PIN {
		t.Errorf("on a locked shelf: status %d, %s", rec.Code, rec.Body)
	}

	// What marks for adults do.
	rec = ta.do("POST", "/admin/settings/adult", lineupForm(csrf, "", "adult", "hide"), c, hx...)
	mustContain(t, "marks hide", rec.Body.String(),
		"Channels, films and series that their sources mark for adults are hidden from devices.", `<option value="hide" selected>`)
	if marks, _ := ta.st.AdultMarks(ctx); marks != store.AdultHide {
		t.Errorf("marks %q", marks)
	}
	if rec = ta.do("POST", "/admin/settings/adult", lineupForm(csrf, "", "adult", "sometimes"), c, hx...); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown choice: status %d", rec.Code)
	}
	var settings apiSettings
	rec = ta.apiDo("PATCH", "settings", `{"adult_marks": "lock"}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &settings); err != nil || settings.AdultMarks != store.AdultLock {
		t.Errorf("marks lock: status %d, %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"adult_marks": true}`, c, h...), http.StatusBadRequest, "bad_json")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"adult_marks": "often"}`, c, h...), http.StatusBadRequest, "bad_adult_marks")
}
