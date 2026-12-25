// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

func paths(all []Choice) string {
	var out []string
	for _, c := range all {
		out = append(out, c.Path)
	}
	return strings.Join(out, " ")
}

// TestChoices finds logos to choose by hand (D185): close names, and a
// search.
func TestChoices(t *testing.T) {
	ctx := context.Background()
	st, k, _ := setup(t)
	one := addPack(t, k, "one", "uk/granite-news-uk.png", "uk/granite-channel-uk.png", "uk/harbour-sport-1-uk.png", "uk/harbour-sport-2-uk.png",
		"canada/granite-news-ca.png", "canada/cedar-ca.png", "café-uno.png", "other/quartz.png")
	two := addPack(t, k, "two", "granite-news-uk.png", "quartz.png")
	for _, tt := range []struct {
		channel store.LogoCandidate
		want    string
	}{
		// The channel's own country first, and no other country's unless its
		// name is the same.
		{store.LogoCandidate{Name: "UK: Granite"}, "uk/granite-news-uk.png granite-news-uk.png uk/granite-channel-uk.png"},
		{store.LogoCandidate{Name: "CA: Granite News HD"}, "canada/granite-news-ca.png"},
		{store.LogoCandidate{Name: "Harbor Sport 2", Category: "UK Sports"}, "uk/harbour-sport-2-uk.png"},
		{store.LogoCandidate{Name: "Cafe Uno"}, "café-uno.png"},
		// Its guide's name counts too.
		{store.LogoCandidate{Name: "G4", GuideNames: []string{"Quartz"}}, "other/quartz.png quartz.png"},
		{store.LogoCandidate{Name: "Nothing Like It"}, ""},
		{store.LogoCandidate{Name: "UK:"}, ""},
	} {
		tt.channel.ID = 7
		got, err := k.Suggest(ctx, []store.LogoCandidate{tt.channel}, 0)
		if err != nil || paths(got[7]) != tt.want {
			t.Errorf("%q: %s, %v; want %s", tt.channel.Name, paths(got[7]), err, tt.want)
		}
	}
	if got, err := k.Suggest(ctx, []store.LogoCandidate{{ID: 1, Name: "Granite"}}, 1); err != nil || len(got[1]) != 1 {
		t.Errorf("one close name: %v, %v", got, err)
	}
	for _, tt := range []struct{ text, place, want string }{
		{"Granite News", "", "uk/granite-news-uk.png canada/granite-news-ca.png granite-news-uk.png"},
		{"granite-news", "ca", "canada/granite-news-ca.png uk/granite-news-uk.png granite-news-uk.png"},
		{"news granite", "", "canada/granite-news-ca.png uk/granite-news-uk.png granite-news-uk.png"},
		{"quartz", "", "other/quartz.png quartz.png"},
		{"CAFE", "", "café-uno.png"},
		{"canada", "", "canada/cedar-ca.png canada/granite-news-ca.png"},
		{"sport 2", "", "uk/harbour-sport-2-uk.png"},
		{"nothing", "", ""},
		{" - ", "", ""},
	} {
		got, more, err := k.Search(ctx, tt.text, tt.place, 0)
		if err != nil || more {
			t.Errorf("%q: more %v, %v", tt.text, more, err)
		}
		if a, b := strings.Fields(paths(got)), strings.Fields(tt.want); len(a) != len(b) || len(a) > 0 && tt.place != "" && a[0] != b[0] {
			t.Errorf("%q in %q: %s, want %s", tt.text, tt.place, paths(got), tt.want)
		}
	}
	// A channel of two lineups gets its close names once.
	if got, err := k.Suggest(ctx, []store.LogoCandidate{{ID: 7, Name: "Cedar"}, {ID: 7, Name: "Cedar"}}, 0); err != nil || paths(got[7]) != "canada/cedar-ca.png" {
		t.Errorf("asked for twice: %s, %v", paths(got[7]), err)
	}
	if got, more, err := k.Search(ctx, "granite", "", 2); err != nil || !more || len(got) != 2 {
		t.Errorf("the first two of more: %s, %v, %v", paths(got), more, err)
	}

	got, _, _ := k.Search(ctx, "quartz", "", 0)
	if len(got) != 2 || got[0].PackID != one || got[1].PackID != two || got[1].Pack != "two" || got[1].Name() != "quartz" {
		t.Fatalf("the two of a name: %+v", got)
	}
	if c, err := k.Choice(ctx, got[1].Address()); err != nil || c != got[1] {
		t.Errorf("one by its address: %+v, %v", c, err)
	}
	for _, gone := range []string{"http://logos.example/a.png", "pack:99/00000001/a.png", store.PackPicture{PackID: one, CRC: 1, Path: "other/quartz.png"}.Address(),
		store.PackPicture{PackID: one, CRC: 1, Path: "a.png"}.Address()} {
		if _, err := k.Choice(ctx, gone); !errors.Is(err, ErrGone) {
			t.Errorf("%s: %v", gone, err)
		}
	}
	found, err := k.Find(ctx, "two", []string{"quartz.png", "gone.png"})
	if err != nil || len(found) != 1 || found["quartz.png"] != got[1].Address() {
		t.Errorf("found by path: %v, %v", found, err)
	}
	if found, err := k.Find(ctx, "three", []string{"quartz.png"}); err != nil || len(found) != 0 {
		t.Errorf("in a pack that is not there: %v, %v", found, err)
	}

	// A pack that is off, or whose file is gone, offers nothing.
	if err := st.SetLogoPackEnabled(ctx, one, false); err != nil {
		t.Fatal(err)
	}
	if err := k.Match(ctx); err != nil {
		t.Fatal(err)
	}
	if close, err := k.Suggest(ctx, []store.LogoCandidate{{ID: 1, Name: "Quartz"}}, 0); err != nil || paths(close[1]) != "quartz.png" {
		t.Errorf("without the first pack: %s, %v", paths(close[1]), err)
	}
	if err := os.Remove(k.path("two.zip")); err != nil {
		t.Fatal(err)
	}
	if got, _, err := k.Search(ctx, "quartz", "", 0); err != nil || len(got) != 0 {
		t.Errorf("without a file: %s, %v", paths(got), err)
	}
}

// TestPicksFollow checks that the logos chosen by hand follow their pictures
// into a pack's new file.
func TestPicksFollow(t *testing.T) {
	ctx := context.Background()
	st, k, _ := setup(t, "Alpha", "Bravo", "Charlie", "Delta")
	one := addPack(t, k, "one", "a.png", "b.png", "c.png", "d.png")
	two := addPack(t, k, "two", "d.png")
	pick := func(name string, pack int64, at string) {
		t.Helper()
		found, err := k.Find(ctx, map[int64]string{one: "one", two: "two"}[pack], []string{at})
		if err != nil || found[at] == "" {
			t.Fatalf("%s: %v, %v", at, found, err)
		}
		cs, err := st.LineupChannels(ctx, store.DefaultLineupID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			if c.Name == name {
				if _, err := st.SetChannelLogo(ctx, c.EntryID, new(found[at])); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	pick("Alpha", one, "a.png")
	pick("Bravo", one, "b.png")
	pick("Charlie", one, "c.png")
	pick("Delta", two, "d.png")
	check := func(when, want string) {
		t.Helper()
		if err := k.Match(ctx); err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(logos(t, k)); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	check("at first", "map[Alpha:a.png Bravo:b.png Charlie:c.png Delta:d.png]")

	// In the new file, a.png is another picture, b.png is in a folder, and
	// c.png is gone.
	f := writePack(t, k, "one-2.zip", "d.png", "e.png")
	if err := os.WriteFile(k.path("one-2.zip"), makeZIP(t, entry{name: "a.png", body: "another"}, entry{name: "new/b.png", body: "b.png"}, entry{name: "e.png", body: "e"}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceLogoPack(ctx, one, f, time.Now()); err != nil {
		t.Fatal(err)
	}
	check("with a new file", "map[Alpha:another Bravo:b.png Delta:d.png]")

	// Without its file, a pack's logos do not show, but come back with it.
	if err := os.Rename(k.path("two.zip"), k.path("away.zip")); err != nil {
		t.Fatal(err)
	}
	k.shut()
	if err := k.Match(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(k.path("away.zip"), k.path("two.zip")); err != nil {
		t.Fatal(err)
	}
	check("with its file again", "map[Alpha:another Bravo:b.png Delta:d.png]")
}

// TestChoicesNearby checks that of logos as close, those of the countries
// that the channels here show come first, the most of them before the
// others, and then those of no country.
func TestChoicesNearby(t *testing.T) {
	ctx := context.Background()
	_, k, _ := setup(t, "US: Alpha", "US: Bravo", "CA: Delta", "Granite")
	addPack(t, k, "one", "de/granite-de.png", "ca/granite-ca.png", "granite.png", "us/granite-us.png")
	got, err := k.Suggest(ctx, []store.LogoCandidate{{ID: 7, Name: "Granite"}}, 0)
	if want := "us/granite-us.png ca/granite-ca.png granite.png de/granite-de.png"; err != nil || paths(got[7]) != want {
		t.Errorf("close names: %s, %v; want %s", paths(got[7]), err, want)
	}
	found, _, err := k.Search(ctx, "granite ", "de", 0)
	if want := "granite.png de/granite-de.png ca/granite-ca.png us/granite-us.png"; err != nil || paths(found) != want {
		t.Errorf("found: %s, %v; want %s", paths(found), err, want)
	}
}
