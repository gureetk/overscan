// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
)

func TestFold(t *testing.T) {
	for name, want := range map[string]string{
		"Evening News 100%": "evening news 100%",
		"École":             "ecole",
		"E\u0301cole":       "ecole", // the accent written as a mark of its own
		"ÅNGSTRÖM":          "angstrom",
		"Łódź":              "lodz",
		"Smørrebrød":        "smorrebrod",
		"Straße":            "strasse",
		"Cœur & Æther":      "coeur & aether",
		"IŞIK":              "isik",
		"ışık":              "isik",
		"Tiếng Việt":        "tieng viet",
		"Город":             "город",
		"ЁЛКА":              "елка",
		"ΕΛΛΆΣ":             "ελλασ",
		"Ελλάς":             "ελλασ",
		"קוֹל":              "קול",
		"أخبار":             "اخبار",
		"Ｗｉｄｅ ᴴᴰ":           "wide hd",
		"が":                 "が", // not か with a mark left out
		"ข่าวเช้า":          "ข่าวเช้า",
		"":                  "",
	} {
		if got := Fold(name); got != want {
			t.Errorf("Fold(%q) = %q, want %q", name, got, want)
		}
		if got := Fold(want); got != want {
			t.Errorf("Fold(%q), folded already, = %q", want, got)
		}
	}
}

// foldedNames are names to search for, and what finds each.
var foldedNames = []struct{ name, query string }{
	{"École du soir", "ecole"},
	{"École du matin", "ÉCOLE"},
	{"Город у моря", "город"},
	{"Ελλάδα", "ΕΛΛΑΔΑ"},
	{"Łódź 100%", "lodz 100%"},
}

// checkFinds checks that a search finds each of foldedNames, and no other,
// by its query.
func checkFinds(t *testing.T, what string, search func(query string) ([]string, error)) {
	t.Helper()
	for _, f := range foldedNames {
		want := []string{f.name}
		if strings.HasPrefix(f.name, "École") {
			want = []string{"École du matin", "École du soir"}
		}
		got, err := search(f.query)
		slices.Sort(got)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s for %q: %q, %v; want %q", what, f.query, got, err, want)
		}
	}
	if got, err := search("école du midi"); err != nil || len(got) != 0 {
		t.Errorf("%s for a name that no one has: %q, %v", what, got, err)
	}
}

// foundNames returns the names of what a search returned.
func foundNames[T any](found []T, name func(T) string) []string {
	out := []string{}
	for _, f := range found {
		out = append(out, name(f))
	}
	return out
}

// TestPortalTitlesFold searches what a page of a Stalker portal's shelf
// brought, and then brought under another name.
func TestPortalTitlesFold(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	portal := addSources(t, s, portalSource("portal"))["portal"]
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if err := s.ApplyPortalCategories(ctx, portal, KindMovie, []LibraryCategory{{Key: "vod:1", Name: "Drama"}}, at); err != nil {
		t.Fatal(err)
	}
	shelves, err := s.Shelves(ctx, KindMovie, EverySource)
	if err != nil || len(shelves) != 1 {
		t.Fatalf("shelves %+v, %v", shelves, err)
	}
	for _, name := range []string{"École", "Город", "Harbour"} {
		if err := s.ApplyPortalPage(ctx, shelves[0].ID, 1, []PortalItem{{Kind: KindMovie, Title: LibraryTitle{Key: "1", Name: name}}}, 1, at); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{"ecole", "ГОРОД", "harbour"} {
			want := []string{}
			if Fold(q) == Fold(name) {
				want = []string{name}
			}
			if rows, err := s.SearchTitles(ctx, q, 5, EverySource); err != nil || !reflect.DeepEqual(append([]string{}, names(rows)...), want) {
				t.Errorf("%q with the film named %q: %q, %v", q, name, names(rows), err)
			}
		}
	}
}

// TestSearchesFoldNames has every search find names whatever their case and
// accents, in every alphabet: of films, for a box, for a player and in the
// admin; of programmes, of a source's guide and of the household's own; and
// of channels and categories in the admin.
func TestSearchesFoldNames(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	ids := addSources(t, s, testSource("one", 1, "provider"))
	den, err := s.AddSource(ctx, source.Settings{Name: "den", Type: source.TypeJellyfin, URL: "http://jellyfin.example:8096",
		Password: "0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	titleList := []LibraryTitle{{Key: "0", Category: "c", Name: "Plain Name"}}
	shelves := []LibraryCategory{{Key: "c", Name: "Films"}}
	channels := []CatalogChannel{{IdentityKey: "x", Name: "Plain Name", Category: "Plain", StreamURL: "http://provider.example/x.ts"}}
	for i, f := range foldedNames {
		key := string(rune('a' + i))
		titleList = append(titleList, LibraryTitle{Key: key, Category: "c", Name: f.name})
		channels = append(channels, CatalogChannel{IdentityKey: key, Name: f.name, Category: f.name,
			StreamURL: "http://provider.example/" + key + ".ts"})
	}
	// They had other names at the read before.
	renamed := slices.Clone(titleList)
	for i := range renamed {
		renamed[i].Name = "École du midi"
	}
	for _, list := range [][]LibraryTitle{renamed, titleList} {
		if _, err := s.ApplyLibrary(ctx, den, KindMovie, shelves, list, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ApplyCatalog(ctx, ids["one"], channels, at); err != nil {
		t.Fatal(err)
	}

	checkFinds(t, "a box's search", func(q string) ([]string, error) {
		rows, err := s.SearchTitles(ctx, q, 10, EverySource)
		return names(rows), err
	})
	checkFinds(t, "a player's search", func(q string) ([]string, error) {
		rows, _, err := s.TitlePage(ctx, KindMovie, 0, q, ByName, 0, 10, false, EverySource)
		return foundNames(rows, func(t TitleListing) string { return t.Name }), err
	})
	checkFinds(t, "the admin's films", func(q string) ([]string, error) {
		rows, _, err := s.AdminTitles(ctx, TitleQuery{Kind: KindMovie, Text: q}, 0, 10)
		return foundNames(rows, func(t AdminTitle) string { return t.Name }), err
	})
	checkFinds(t, "the films for an own channel", func(q string) ([]string, error) {
		rows, err := s.OwnTitleChoices(ctx, q, 10)
		return foundNames(rows, func(c OwnChoice) string { return c.Name }), err
	})
	checkFinds(t, "a lineup's channels", func(q string) ([]string, error) {
		rows, _, err := s.LineupEntries(ctx, DefaultLineupID, EntryQuery{Text: q})
		return foundNames(rows, func(e LineupEntry) string { return e.Name }), err
	})
	checkFinds(t, "the channels and their guides", func(q string) ([]string, error) {
		rows, _, err := s.ChannelGuides(ctx, ShowAll, q, 0, 10)
		return foundNames(rows, func(c ChannelGuide) string { return c.Name }), err
	})
	checkFinds(t, "the categories for a lineup", func(q string) ([]string, error) {
		rows, _, err := s.LineupCategories(ctx, DefaultLineupID, q)
		return foundNames(rows, func(c LineupCategory) string { return c.Name }), err
	})
	checkFinds(t, "a source's categories", func(q string) ([]string, error) {
		rows, _, err := s.SourceCategories(ctx, ids["one"], KindLive, q)
		return foundNames(rows, func(c SourceCategory) string { return c.Name }), err
	})

	// A source's guide, which is then read again with none of its
	// programmes: those that have ended are carried over (D83).
	entries, _, err := s.LineupEntries(ctx, DefaultLineupID, EntryQuery{})
	if err != nil || len(entries) != len(channels) {
		t.Fatalf("the lineup: %+v, %v", entries, err)
	}
	programmes := func(day time.Time) func(string) ([]string, error) {
		return func(q string) ([]string, error) {
			rows, err := s.SearchProgrammes(ctx, DefaultLineupID, q, day, day.Add(24*time.Hour), 10)
			return foundNames(rows, func(p EntryProgramme) string { return p.Title }), err
		}
	}
	addAll := func(add func(context.Context, GuideProgramme) error, channel int64) {
		t.Helper()
		for i, f := range append(foldedNames[:len(foldedNames):len(foldedNames)], struct{ name, query string }{"Plain Name", ""}) {
			start := at.Add(time.Duration(i) * time.Hour)
			if err := add(ctx, GuideProgramme{ChannelID: channel, Start: start, Stop: start.Add(time.Hour), Title: f.name}); err != nil {
				t.Fatal(err)
			}
		}
	}
	w, err := s.BeginGuide(ctx, ids["one"])
	if err != nil {
		t.Fatal(err)
	}
	addAll(w.Add, entries[0].ChannelID)
	if err := w.Commit(ctx, at, "hash"); err != nil {
		t.Fatal(err)
	}
	checkFinds(t, "a source's guide", programmes(at))
	later := at.Add(12 * time.Hour)
	if w, err = s.BeginGuide(ctx, ids["one"]); err != nil {
		t.Fatal(err)
	}
	w.KeepPast(24 * time.Hour)
	if err := w.Commit(ctx, later, "hash"); err != nil {
		t.Fatal(err)
	}
	checkFinds(t, "a source's past programmes", programmes(at))

	// A guide of the household's own, for another channel.
	if w, err = s.BeginGuide(ctx, ids["one"]); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(ctx, later, "hash"); err != nil {
		t.Fatal(err)
	}
	g, err := s.AddGuide(ctx, GuideSettings{Name: "extra", Address: "http://guide.example/"}, at)
	if err != nil {
		t.Fatal(err)
	}
	listed := []GuideListing{{XMLTVID: "alpha.example", Names: []string{"Alpha"}}}
	read := func(at time.Time, fill bool) {
		t.Helper()
		r, err := s.BeginGuideRead(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		of, err := r.ListChannels(ctx, listed, at)
		if err != nil {
			t.Fatal(err)
		}
		if fill {
			addAll(r.Add, of["alpha.example"])
		}
		r.KeepPast(24 * time.Hour)
		if err := r.Commit(ctx, at, "hash", GuideRead{Listed: 1, Kept: []int64{of["alpha.example"]},
			Matches: []GuideMatch{{ChannelID: entries[1].ChannelID, GuideChannelID: of["alpha.example"]}}}); err != nil {
			t.Fatal(err)
		}
	}
	read(at, true)
	checkFinds(t, "a guide of the household's own", programmes(at))
	read(later, false)
	checkFinds(t, "its past programmes", programmes(at))
}
