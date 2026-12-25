// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLogoPacks keeps packs: their names, order, files and countries, and
// what a change to one does to the others.
func TestLogoPacks(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	add := func(name string) int64 {
		t.Helper()
		id, err := s.AddLogoPack(ctx, name, LogoPackFile{File: "f/" + name + ".zip", Bytes: 7, Pictures: 3, SVG: 1, Large: 2, Unread: 4,
			Countries: map[string]int{"gb": 2, "ca": 1}}, at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	names := func() string {
		t.Helper()
		ps, err := s.LogoPacks(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for i, p := range ps {
			if p.Position != i+1 {
				t.Errorf("%s is at %d, not %d", p.Name, p.Position, i+1)
			}
			out = append(out, p.Name)
		}
		return strings.Join(out, " ")
	}
	one, two, three := add(" One "), add("Two"), add("Three")
	if got := names(); got != "One Two Three" {
		t.Errorf("the packs %q", got)
	}
	p, err := s.LogoPack(ctx, one)
	want := LogoPack{ID: one, Name: "One", LogoPackFile: LogoPackFile{File: "f/ One .zip", Bytes: 7, Pictures: 3, SVG: 1, Large: 2, Unread: 4,
		Countries: map[string]int{"gb": 2, "ca": 1}}, Enabled: true, Position: 1, AddedAt: at,
		Places: []PackCountry{{Code: "ca", Pictures: 1}, {Code: "gb", Pictures: 2}}}
	if err != nil || !reflect.DeepEqual(p, want) {
		t.Errorf("the first pack %+v, %v; want %+v", p, err, want)
	}
	if name, file, err := s.LogoPackPath(ctx, two); err != nil || name != "Two" || file != "f/Two.zip" {
		t.Errorf("the second pack's file %q, %q, %v", name, file, err)
	}

	for _, m := range []struct {
		id   int64
		to   int
		want string
	}{{three, 1, "Three One Two"}, {three, 9, "One Two Three"}, {two, 0, "Two One Three"}, {two, 2, "One Two Three"}} {
		if err := s.MoveLogoPack(ctx, m.id, m.to); err != nil || names() != m.want {
			t.Errorf("moved to %d: %q, %v; want %q", m.to, names(), err, m.want)
		}
	}

	if _, err := s.AddLogoPack(ctx, "One", LogoPackFile{File: "x"}, at); !errors.Is(err, ErrPackExists) {
		t.Errorf("a second pack of a name: %v", err)
	}
	if err := s.RenameLogoPack(ctx, two, "One"); !errors.Is(err, ErrPackExists) {
		t.Errorf("a pack renamed as another: %v", err)
	}
	for _, bad := range []string{"", "  ", "a\nb", strings.Repeat("é", MaxPackName+1), "\xff"} {
		if err := s.RenameLogoPack(ctx, two, bad); !errors.Is(err, ErrPackName) {
			t.Errorf("a pack named %q: %v", bad, err)
		}
	}
	if err := s.RenameLogoPack(ctx, two, "Zwei"); err != nil || names() != "One Zwei Three" {
		t.Errorf("renamed: %q, %v", names(), err)
	}

	// The countries ticked stay with a new file, though it lacks one.
	if err := s.TickPackCountries(ctx, one, []string{"ca", "gb"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceLogoPack(ctx, one, LogoPackFile{File: "g/one.zip", Bytes: 9, Pictures: 5, Countries: map[string]int{"gb": 4, "fr": 1}}, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	p, err = s.LogoPack(ctx, one)
	if err != nil || p.File != "g/one.zip" || p.Pictures != 5 || p.SVG != 0 || !p.AddedAt.Equal(at) || !p.ReplacedAt.Equal(at.Add(time.Hour)) ||
		!reflect.DeepEqual(p.Places, []PackCountry{{Code: "fr", Pictures: 1}, {Code: "gb", Pictures: 4, Ticked: true}}) {
		t.Errorf("the pack replaced %+v, %v", p, err)
	}
	if err := s.ReplaceLogoPack(ctx, one, LogoPackFile{File: "h/one.zip", Countries: map[string]int{"ca": 1}}, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.LogoPack(ctx, one); !reflect.DeepEqual(p.Places, []PackCountry{{Code: "ca", Pictures: 1, Ticked: true}}) {
		t.Errorf("the countries of a file that has one again: %+v", p.Places)
	}
	if err := s.TickPackCountries(ctx, one, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.LogoPack(ctx, one); !reflect.DeepEqual(p.Places, []PackCountry{{Code: "ca", Pictures: 1}}) {
		t.Errorf("the countries with none ticked: %+v", p.Places)
	}

	if err := s.DeleteLogoPack(ctx, one, at); err != nil || names() != "Zwei Three" {
		t.Errorf("after one was removed: %q, %v", names(), err)
	}
	for name, err := range map[string]error{
		"read":     func() error { _, err := s.LogoPack(ctx, one); return err }(),
		"found":    func() error { _, _, err := s.LogoPackPath(ctx, one); return err }(),
		"removed":  s.DeleteLogoPack(ctx, one, at),
		"renamed":  s.RenameLogoPack(ctx, one, "Gone"),
		"moved":    s.MoveLogoPack(ctx, one, 1),
		"replaced": s.ReplaceLogoPack(ctx, one, LogoPackFile{File: "x"}, at),
		"turned":   s.SetLogoPackEnabled(ctx, one, true),
		"ticked":   s.TickPackCountries(ctx, one, []string{"gb"}),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("a pack that is gone %s: %v", name, err)
		}
	}
	for i := 3; i <= MaxLogoPacks; i++ {
		add("Pack " + strconv.Itoa(i))
	}
	if _, err := s.AddLogoPack(ctx, "One more", LogoPackFile{File: "x"}, at); !errors.Is(err, ErrTooManyPacks) {
		t.Errorf("a pack too many: %v", err)
	}
}

// TestLogoOrder checks the order in which a channel's logos are tried for
// each choice of what comes first (D184), and that every reader of logos
// agrees; what a logo that does not load gives way to; and which logos are
// checked.
func TestLogoOrder(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	// Each channel's name says which logos it has: its own, its guide's, its
	// pack's.
	chs := grouped("own guide pack/News", "own guide/News", "own pack/News", "guide pack/News", "own/News", "guide/News", "pack/News", "none/News")
	for i := range chs {
		if strings.Contains(chs[i].Name, "own") {
			chs[i].Logo = "http://own.example/" + chs[i].Name
		}
	}
	apply(t, s, src, at, chs)
	g, err := s.AddGuide(ctx, GuideSettings{Name: "extra", Address: "http://guide.example/"}, at)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := s.AddLogoPack(ctx, "Made up", LogoPackFile{File: "a/pack.zip", Pictures: 9, Countries: map[string]int{"gb": 9}}, at)
	if err != nil {
		t.Fatal(err)
	}
	var listed []GuideListing
	var packed []LogoMatch
	entries := map[string]LineupChannel{}
	for _, c := range chs {
		entries[c.Name] = entryNamed(t, s, c.Name)
		if strings.Contains(c.Name, "guide") {
			listed = append(listed, GuideListing{XMLTVID: c.Name, Names: []string{c.Name}, Icon: "http://guide.example/" + c.Name})
		}
		if strings.Contains(c.Name, "pack") {
			packed = append(packed, LogoMatch{ChannelID: entries[c.Name].ChannelID, PackID: pack, Address: "pack:1/00000001/" + c.Name, How: LogoByName})
		}
	}
	readGuide(t, s, g, at, 0, listed, nil, func(ids map[string]int64) []GuideMatch {
		var out []GuideMatch
		for name, id := range ids {
			out = append(out, GuideMatch{ChannelID: entries[name].ChannelID, GuideChannelID: id})
		}
		return out
	})
	fits := map[int64]map[string]int{pack: {"gb": 3, "xx": 1}}
	if changed, err := s.SetLogoMatches(ctx, packed, fits); err != nil || !changed {
		t.Fatalf("the matches: %v, %v", changed, err)
	}
	if changed, err := s.SetLogoMatches(ctx, packed, fits); err != nil || changed {
		t.Errorf("the same matches again: %v, %v", changed, err)
	}
	if p, err := s.LogoPack(ctx, pack); err != nil || p.ByName != 4 || p.Matched() != 4 || p.Places[0].Fits != 3 {
		t.Errorf("the pack %+v, %v", p, err)
	}

	origin := map[string]string{"own": "http://own.example/", "guide": "http://guide.example/", "pack": "pack:1/00000001/", "": ""}
	from := map[string]string{"own": LogoFromSource, "guide": LogoFromGuide, "pack": LogoFromPack, "": LogoFromNothing}
	check := func(when, order string) {
		t.Helper()
		cs, err := s.LineupChannels(ctx, DefaultLineupID)
		if err != nil || len(cs) != len(chs) {
			t.Fatalf("%s: %d channels, %v", when, len(cs), err)
		}
		use := map[string]int{}
		for _, c := range cs {
			first := ""
			for _, o := range strings.Fields(order) {
				if strings.Contains(c.Name, o) {
					first = o
					break
				}
			}
			use[from[first]]++
			want := origin[first]
			if want != "" {
				want += c.Name
			}
			if c.Logo != want {
				t.Errorf("%s: %q shows %q, want %q", when, c.Name, c.Logo, want)
			}
			info, err := s.EntryLogoInfo(ctx, DefaultLineupID, c.EntryID)
			if err != nil || info.Address != want || info.From != from[first] || (info.Pack == "Made up") != strings.Contains(c.Name, "pack") {
				t.Errorf("%s: %q's logo %+v, %v", when, c.Name, info, err)
			}
			if logo, _, err := s.EntryLogo(ctx, c.EntryID); err != nil || logo != want {
				t.Errorf("%s: %q is served %q, %v", when, c.Name, logo, err)
			}
		}
		got, err := s.LogoUse(ctx)
		if err != nil || !reflect.DeepEqual(got.From, use) || got.Pack[pack] != use[LogoFromPack] {
			t.Errorf("%s: the use of logos %+v, %v; want %v", when, got, err, use)
		}
	}
	set := func(choice, how string) {
		t.Helper()
		if err := s.SetLogoSource(ctx, choice); err != nil {
			t.Fatal(err)
		}
		if err := s.SetGuideLogos(ctx, g, how); err != nil {
			t.Fatal(err)
		}
	}
	check("at first", "own guide pack")
	for _, tt := range []struct{ choice, how, order string }{
		{LogosFromSource, GuideLogosFill, "own guide pack"},
		{LogosFromSource, GuideLogosFirst, "guide own pack"},
		{LogosFromSource, GuideLogosNone, "own pack"},
		{LogosFromGuide, GuideLogosFill, "guide own pack"},
		{LogosFromGuide, GuideLogosFirst, "guide own pack"},
		{LogosFromGuide, GuideLogosNone, "own pack"},
		{LogosFromPack, GuideLogosFill, "pack own guide"},
		{LogosFromPack, GuideLogosFirst, "pack guide own"},
		{LogosFromPack, GuideLogosNone, "pack own"},
	} {
		set(tt.choice, tt.how)
		check(tt.choice+", the guide "+tt.how, tt.order)
	}
	for _, bad := range []string{"", "hand", "source"} {
		if err := s.SetLogoSource(ctx, bad); err == nil {
			t.Errorf("logos come first from %q", bad)
		}
	}

	// The logos to check: with the packs' first, not a channel's own on
	// account of its pack's.
	due := func() map[string]bool {
		t.Helper()
		fs, err := s.LogosToCheck(ctx, at, 24*time.Hour, 30*24*time.Hour, 50)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, f := range fs {
			out[f.Address] = true
		}
		return out
	}
	set(LogosFromPack, GuideLogosNone)
	if got := due(); len(got) != 4 || !got["pack:1/00000001/own pack"] {
		t.Errorf("to check with the packs' first: %v", got)
	}
	set(LogosFromSource, GuideLogosNone)
	if got := due(); len(got) != 6 || !got["http://own.example/own pack"] || got["http://own.example/own"] {
		t.Errorf("to check with the source's first: %v", got)
	}

	// A logo that does not load gives way to the next.
	set(LogosFromPack, GuideLogosFill)
	for _, step := range []struct{ fails, want string }{
		{"pack:1/00000001/own guide pack", "http://own.example/own guide pack"},
		{"http://own.example/own guide pack", "http://guide.example/own guide pack"},
		{"http://guide.example/own guide pack", ""},
	} {
		if err := s.SetLogoCheck(ctx, step.fails, false, at); err != nil {
			t.Fatal(err)
		}
		if got := entryNamed(t, s, "own guide pack").Logo; got != step.want {
			t.Errorf("without %s: %q, want %q", step.fails, got, step.want)
		}
	}

	// The pictures that channels use are not tidied away.
	named := map[string]bool{}
	if err := s.PictureAddresses(ctx, func(a string) { named[a] = true }); err != nil {
		t.Fatal(err)
	}
	if !named["pack:1/00000001/pack"] {
		t.Error("a pack's picture that a channel uses is not named")
	}

	// A pack that is off gives no logo from then on, and neither does one
	// that is removed.
	if err := s.SetLogoPackEnabled(ctx, pack, false); err != nil {
		t.Fatal(err)
	}
	if got := entryNamed(t, s, "pack").Logo; got != "" {
		t.Errorf("a pack that is off gives %q", got)
	}
	if err := s.SetLogoPackEnabled(ctx, pack, true); err != nil {
		t.Fatal(err)
	}
	if got := entryNamed(t, s, "pack").Logo; got == "" {
		t.Error("a pack that is on again gives nothing")
	}
	if changed, err := s.SetLogoMatches(ctx, packed[:1], nil); err != nil || !changed || entryNamed(t, s, "pack").Logo != "" {
		t.Errorf("a match that is gone: %v, %v, %q", changed, err, entryNamed(t, s, "pack").Logo)
	}
	if err := s.DeleteLogoPack(ctx, pack, at); err != nil {
		t.Fatal(err)
	}
	if got := entryNamed(t, s, "own guide pack").Logo; got != "" {
		t.Errorf("a pack that is removed gives %q", got)
	}
}

// TestLogoCandidates checks which channels can take a pack's logo, and what
// they are matched by.
func TestLogoCandidates(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	chs := grouped("Alpha/UK| News", "Bravo", "Charlie/Gone")
	chs[0].XMLTVID = "alpha.uk"
	apply(t, s, src, at, chs)
	bravo := entryNamed(t, s, "Bravo")
	g, err := s.AddGuide(ctx, GuideSettings{Name: "extra", Address: "http://guide.example/"}, at)
	if err != nil {
		t.Fatal(err)
	}
	readGuide(t, s, g, at, 0, []GuideListing{{XMLTVID: "bravo.ca", Names: []string{"Bravo", "Bravo TV"}}}, nil, func(ids map[string]int64) []GuideMatch {
		return []GuideMatch{{ChannelID: bravo.ChannelID, GuideChannelID: ids["bravo.ca"]}}
	})
	apply(t, s, src, at.Add(time.Hour), chs[:2])
	if _, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Ours", Profile: "h264-720p", Rate: OwnRate24}, at); err != nil {
		t.Fatal(err)
	}
	var got []LogoCandidate
	if err := s.LogoCandidates(ctx, func(c LogoCandidate) { c.ID = 0; got = append(got, c) }); err != nil {
		t.Fatal(err)
	}
	want := []LogoCandidate{{Name: "Alpha", Category: "UK| News", XMLTVID: "alpha.uk"},
		{Name: "Bravo", GuideID: "bravo.ca", GuideNames: []string{"Bravo", "Bravo TV"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the channels %+v, want %+v", got, want)
	}
}
