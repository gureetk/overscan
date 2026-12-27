// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

func TestRankOf(t *testing.T) {
	for _, c := range []struct {
		name, query string
		want        int
	}{
		{"Bowls", "bowls", 0}, {"Écluse", "ecluse", 0}, {"Bowls Live", "bowls", 1}, {"XX: Bowls", "bowls", 2}, {"The Bowls (New)", "bowls", 2},
		{"One|Bowls", "bow", 2}, {"Rainbows", "bow", 3},
	} {
		if got := rankOf(c.name, c.query); got != c.want {
			t.Errorf("%q answers %q with %d, not %d", c.name, c.query, got, c.want)
		}
	}
}

// TestSearch looks for channels, programmes, films and series, people and
// devices, playlists, categories, sources and settings from any page (D195).
func TestSearch(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _ := ta.withLineup()
	ctx := context.Background()
	hx := []string{"HX-Request", "true"}
	ta.clock = time.Date(2026, 11, 13, 20, 42, 0, 0, time.UTC)
	ta.withProgrammes(guideHour{"Alpha", -12, 18, "Newsline"}, guideHour{"Alpha", 18, 78, "Alpine Skiing"}, guideHour{"Bravo", 18, 78, "Alpine Skiing"},
		guideHour{"Bravo", 78, 138, "Alpine Skiing"}, guideHour{"Bravo", 138, 200, "Alps"}, guideHour{"Bravo", -60, -10, "Alpine Skiing"})
	ids := ta.entryIDs()
	if err := ta.st.SetEntriesVisibility(ctx, store.DefaultLineupID, []int64{ids["Charlie"]}, store.Hidden); err != nil {
		t.Fatal(err)
	}
	find := func(q string) string {
		t.Helper()
		rec := ta.do("GET", "/admin/search/hits?"+url.Values{"q": {q}}.Encode(), nil, c, hx...)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("search for %q: status %d", q, rec.Code)
		}
		return rec.Body.String()
	}
	hit := func(name, text string) string {
		return `<span class="hit-name">` + html.EscapeString(name) + `</span><span class="hit-text">` + html.EscapeString(text) + `</span>`
	}

	// The bar of every page has it, and it works without the script.
	page := ta.do("GET", "/admin/search?q=alp", nil, c).Body.String()
	mustContain(t, "its page", page, "<title>alp · Search – Overscan</title>", `<a class="bar-search" href="/admin/search" data-search`,
		`<input type="search" name="q" value="alp"`, hit("1 Alpha", "Newsline is on, until 21:00"), `role="status">4 found</p>`)
	mustNotContain(t, "its page", page, `role="option"`)
	mustContain(t, "with nothing typed", ta.do("GET", "/admin/search", nil, c).Body.String(), "<title>Search – Overscan</title>", " autofocus>")

	// Channels, by name and by number, and the programmes of the next week,
	// each show's next one first.
	page = find("alp")
	mustContain(t, "channels", page, `<h2 id="hits-0">Channels</h2>`, `href="/admin/lineup?edit=`+itoa(ids["Alpha"])+`&amp;q=alp" role="option"`,
		hit("Alpine Skiing", "Tonight at 21:00 on Alpha and 1 more"), hit("Alpine Skiing", "Tonight at 22:00 on Bravo"), hit("Alps", "Tonight at 23:00 on Bravo"),
		`href="/admin/lineup/guide?at=2026-11-13T21%3A00%3A00Z&amp;entry=`+itoa(ids["Alpha"])+`&amp;start=2026-11-13T21%3A00%3A00Z"`)
	inOrder(t, "channels", page, "1 Alpha", "In the guide", "Tonight at 21:00", "Tonight at 23:00", "Tonight at 22:00")
	mustContain(t, "one on now", find("newsl"), hit("Newsline", "On now, until 21:00, on Alpha"))
	mustContain(t, "a number", find("2"), hit("2 Bravo", "Sports"))
	mustContain(t, "a hidden channel", find("charlie"), hit("3 Charlie", "Hidden"))
	mustContain(t, "nothing", find("zzz"), "Nothing here is called that.")
	if got := find("  "); strings.Contains(got, "Nothing here") || strings.Contains(got, "hit") {
		t.Errorf("for no text: %s", got)
	}

	// A channel that another playlist has and the household's has not.
	copied, err := ta.st.CopyLineup(ctx, store.DefaultLineupID, "Upstairs")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a playlist", find("upst"), hit("Upstairs", "Playlist, 3 channels"), `href="/admin/lineup?lineup=`+itoa(copied)+`"`)
	page = find("sports")
	mustContain(t, "categories", page, "Playlists and categories", hit("Sports", "Category, 2 channels"), hit("Sports", "Category, 2 channels, in Upstairs"))
	if n := strings.Count(find("alpha"), "Alpha</span>"); n != 1 {
		t.Errorf("a channel of two playlists is found %d times", n)
	}

	// People, their devices, and those that wait or were turned away.
	upstairs, err := ta.st.AddAccount(ctx, "Upper floor")
	if err != nil {
		t.Fatal(err)
	}
	for _, mac := range []string{"00:1A:79:00:00:01", "00:1A:79:00:00:02", "00:1A:79:00:00:03"} {
		if _, err := ta.st.SeeDevice(ctx, mac, "MAG322", ta.clock); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ta.st.ApproveDevice(ctx, "00:1A:79:00:00:01", upstairs.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ta.st.BlockDevice(ctx, "00:1A:79:00:00:03"); err != nil {
		t.Fatal(err)
	}
	page = find("mag322")
	mustContain(t, "devices", page, "People and devices", hit("00:1A:79:00:00:01", "MAG322, in Upper floor"), hit("00:1A:79:00:00:02", "MAG322, wants to join"),
		hit("00:1A:79:00:00:03", "MAG322, turned away"), `href="/admin/accounts/`+itoa(upstairs.ID)+`?device=00%3A1A%3A79%3A00%3A00%3A01"`, `href="/admin/devices/away"`)
	mustContain(t, "a person", find("upper"), hit("Upper floor", "Person"), `href="/admin/accounts/`+itoa(upstairs.ID)+`"`)
	mustContain(t, "an address", find("79:00:00:02"), "MAG322, wants to join")
	mustContain(t, "a source", find("main"), hit("main", "Source"), `href="/admin/sources/`+itoa(ta.sourceID("main"))+`"`)

	// A setting, by what else it is called too.
	mustContain(t, "a setting", find("shared tuner"), hit("One stream for boxes on the same channel", "Settings, Playback"), `href="/admin/settings/playback#shared-tuner"`)
	mustNotContain(t, "a part of a word", find("uner"), "Settings and pages")
}

// TestSearchTitles finds films and series, the hidden ones last.
func TestSearchTitles(t *testing.T) {
	ta := newTestAdmin(t)
	c, _ := ta.withLibrary()
	films := ta.titleIDs(store.KindMovie)
	if _, err := ta.st.SetTitlesHidden(context.Background(), []int64{films["The Long Field"]}, true); err != nil {
		t.Fatal(err)
	}
	page := ta.do("GET", "/admin/search/hits?q=l", nil, c, "HX-Request", "true").Body.String()
	mustNotContain(t, "one letter", page, "Films and series")
	page = ta.do("GET", "/admin/search/hits?q=la", nil, c, "HX-Request", "true").Body.String()
	mustContain(t, "a film", page, "Films and series", `<span class="hit-name">Paper Lanterns</span><span class="hit-text">Film, 2019</span>`,
		`href="/admin/movies?q=la&amp;title=`+itoa(films["Paper Lanterns"])+`"`)
	mustContain(t, "a hidden film", ta.do("GET", "/admin/search/hits?q=long", nil, c, "HX-Request", "true").Body.String(), `<span class="hit-text">Film, 2024, hidden</span>`)
	mustContain(t, "a series", ta.do("GET", "/admin/search/hits?q=coast", nil, c, "HX-Request", "true").Body.String(),
		`<span class="hit-name">Coastline</span><span class="hit-text">Series</span>`, `href="/admin/series?q=coast&amp;title=`)
}

// TestSearchPlaces opens every setting and page that the search finds, and
// checks that the page calls it so and has the part that it leads to.
func TestSearchPlaces(t *testing.T) {
	ta := newTestAdmin(t)
	c, _ := ta.withLineup()
	ta.UseRecorder(&fakeRecorder{dir: t.TempDir(), st: ta.st})
	if err := ta.st.SetRecordingsCap(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	// Pages whose heading says what they are part of.
	headings := map[string]string{"Add a guide": "Add a source", "Add logos": "Add a source"}
	for _, p := range searchIndex {
		path, part, _ := strings.Cut(p.Path, "#")
		rec := ta.do("GET", path, nil, c)
		page := html.UnescapeString(rec.Body.String())
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %s answers %d", p.Name, p.Path, rec.Code)
			continue
		}
		name := p.Name
		if h := headings[name]; h != "" {
			name = h
		}
		if !strings.Contains(page, ">"+name) && !strings.Contains(page, "</svg>"+name) {
			t.Errorf("%s says no %q", p.Path, name)
		}
		if part != "" && !strings.Contains(page, ` id="`+part+`"`) {
			t.Errorf("%s has no part %q", path, part)
		}
		if hits := searchPlaces(p.Name); len(hits) == 0 {
			t.Errorf("%q does not find itself", p.Name)
		}
	}
}
