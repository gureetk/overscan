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

	"overscan.gureet.ca/internal/lineupfile"
	"overscan.gureet.ca/internal/source"
)

func TestPackPicture(t *testing.T) {
	p := PackPicture{PackID: 3, CRC: 0xabc, Path: "uk/granite news.png"}
	a := p.Address()
	if a != "pack:3/00000abc/uk/granite news.png" || !IsPackPicture(a) {
		t.Errorf("the address %q", a)
	}
	if got, ok := ParsePackPicture(a); !ok || got != p {
		t.Errorf("%s names %+v, %v", a, got, ok)
	}
	for _, bad := range []string{"", "pack:", "pack:3", "pack:3/00000abc", "pack:3/00000abc/", "pack:0/00000abc/a.png", "pack:-1/00000abc/a.png",
		"pack:3/abc/a.png", "pack:3/zzzzzzzz/a.png", "http://logos.example/a.png"} {
		if _, ok := ParsePackPicture(bad); ok {
			t.Errorf("%q was read", bad)
		}
	}
}

// picture is the address of a made-up picture of a pack.
func picture(pack int64, path string) string {
	return PackPicture{PackID: pack, CRC: 1, Path: path}.Address()
}

// TestPackPicks checks logos chosen by hand from packs (D185): what says
// where they come from, that they follow their pictures, and that the
// channels of a pack that is deleted find theirs by themselves again, the
// household's own among them.
func TestPackPicks(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	chs := grouped("a/News", "b/News", "c/News")
	chs[0].Logo = "http://own.example/a.png"
	apply(t, s, src, at, chs)
	pack := func(name string) int64 {
		t.Helper()
		id, err := s.AddLogoPack(ctx, name, LogoPackFile{File: name}, at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	one, two := pack("One"), pack("Two")
	pick := func(name, address string) {
		t.Helper()
		if err := s.SetEntryLogo(ctx, DefaultLineupID, entryNamed(t, s, name).EntryID, &address); err != nil {
			t.Fatal(err)
		}
	}
	pick("a", picture(one, "a.png"))
	pick("b", picture(two, "b.png"))
	own, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Mine", Logo: picture(one, "mine.png"), Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Bad", Logo: "pack:one/mine.png", Profile: "h264-720p", Rate: OwnRate25}, at); err == nil {
		t.Error("an own channel took a logo that names no picture")
	}
	picks := func() string {
		t.Helper()
		var out []string
		if err := s.PackPicks(ctx, func(a string, n int) { out = append(out, a+" "+strconv.Itoa(n)) }); err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, ", ")
	}
	if got := picks(); got != "pack:1/00000001/a.png 1, pack:1/00000001/mine.png 1, pack:2/00000001/b.png 1" {
		t.Errorf("the picks: %s", got)
	}
	if p, err := s.LogoPack(ctx, one); err != nil || p.Picks != 2 || p.Matched() != 0 {
		t.Errorf("the first pack %+v, %v", p, err)
	}
	for name, want := range map[string]EntryLogoInfo{
		"a":    {Address: picture(one, "a.png"), From: LogoFromHand, Pack: "One"},
		"Mine": {Address: picture(one, "mine.png"), From: LogoFromSource, Pack: "One"},
	} {
		info, err := s.EntryLogoInfo(ctx, DefaultLineupID, entryNamed(t, s, name).EntryID)
		if err != nil || info.Address != want.Address || info.From != want.From || info.Pack != want.Pack {
			t.Errorf("%s's logo %+v, %v", name, info, err)
		}
	}
	use, err := s.LogoUse(ctx)
	if err != nil || use.From[LogoFromHand] != 3 || use.Pack[one] != 2 || use.Pack[two] != 1 {
		t.Errorf("the use of logos %+v, %v", use, err)
	}

	// They follow their pictures, and a picture that is gone gives the
	// channel its own logo again.
	if err := s.MovePackPicks(ctx, map[string]string{picture(one, "a.png"): "", picture(one, "mine.png"): "pack:1/00000002/mine.png"}, at); err != nil {
		t.Fatal(err)
	}
	if got := entryNamed(t, s, "a").Logo; got != "http://own.example/a.png" {
		t.Errorf("a shows %q", got)
	}
	if got := entryNamed(t, s, "Mine").Logo; got != "pack:1/00000002/mine.png" {
		t.Errorf("the household's own channel shows %q", got)
	}
	if err := s.MovePackPicks(ctx, map[string]string{"http://own.example/a.png": ""}, at); err == nil {
		t.Error("an address of the web moved as a pack's")
	}

	// A pack that is off keeps what was chosen by hand from it.
	if err := s.SetLogoPackEnabled(ctx, two, false); err != nil {
		t.Fatal(err)
	}
	if got := entryNamed(t, s, "b").Logo; got != picture(two, "b.png") {
		t.Errorf("with its pack off, b shows %q", got)
	}

	// In every lineup that has the channel, but where its logo was set by
	// hand already.
	other, err := s.CopyLineup(ctx, DefaultLineupID, "Other")
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.CopyLineup(ctx, DefaultLineupID, "Third")
	if err != nil {
		t.Fatal(err)
	}
	none := ""
	c := entryNamed(t, s, "c").EntryID
	if err := s.SetEntryLogo(ctx, third, entryIn(t, s, third, "c").ID, &none); err != nil {
		t.Fatal(err)
	}
	address := picture(one, "c.png")
	if n, err := s.SetChannelLogo(ctx, c, &address); err != nil || n != 2 {
		t.Errorf("c's logo set in %d lineups, %v", n, err)
	}
	if a, b := entryIn(t, s, other, "c").Logo, entryIn(t, s, third, "c").Logo; a != address || b != "" {
		t.Errorf("c shows %q and %q in the others", a, b)
	}
	// Those that it was set in together change together, back too.
	second := picture(one, "d.png")
	if n, err := s.SetChannelLogo(ctx, c, &second); err != nil || n != 2 || entryIn(t, s, other, "c").Logo != second || entryIn(t, s, third, "c").Logo != "" {
		t.Errorf("c's logo changed in %d lineups, %v", n, err)
	}
	if n, err := s.SetChannelLogo(ctx, c, nil); err != nil || n != 2 || entryIn(t, s, other, "c").Logo != "" {
		t.Errorf("c's logo given back in %d lineups, %v", n, err)
	}
	if _, err := s.SetChannelLogo(ctx, c, &address); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetChannelLogo(ctx, 9999, &address); !errors.Is(err, ErrNotFound) {
		t.Errorf("a channel that is not there: %v", err)
	}

	// Its channels find their logos by themselves once a pack is deleted.
	if err := s.DeleteLogoPack(ctx, one, at); err != nil {
		t.Fatal(err)
	}
	if got := picks(); got != "pack:2/00000001/b.png 3" {
		t.Errorf("the picks without the first pack: %s", got)
	}
	if c, err := s.OwnChannel(ctx, own); err != nil || c.Logo != "" || entryNamed(t, s, "Mine").Logo != "" {
		t.Errorf("the household's own channel %+v, %v", c, err)
	}
}

// TestPackLogosInLineupFiles checks that a lineup file names a pack's logo
// by its pack and its path, and that an import takes it where the caller
// found it, and leaves it out elsewhere.
func TestPackLogosInLineupFiles(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	apply(t, s, src, at, grouped("a/News", "b/News"))
	pack, err := s.AddLogoPack(ctx, "Made up", LogoPackFile{File: "x"}, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		address := picture(pack, "uk/"+name+".png")
		if err := s.SetEntryLogo(ctx, DefaultLineupID, entryNamed(t, s, name).EntryID, &address); err != nil {
			t.Fatal(err)
		}
	}
	f, err := s.ExportLineups(ctx)
	if err != nil || f.Version != 5 || len(f.Lineups[0].Channels) != 2 {
		t.Fatalf("exported %+v, %v", f, err)
	}
	for i, name := range []string{"a", "b"} {
		if c := f.Lineups[0].Channels[i]; c.Logo != "" || c.PackLogo == nil || *c.PackLogo != (lineupfile.PackLogo{Pack: "Made up", Picture: "uk/" + name + ".png"}) {
			t.Errorf("exported %+v, %+v", c, c.PackLogo)
		}
	}
	f.Lineups[0].Channels[0].PackLogo.Address = picture(pack, "uk/a.png")
	got, err := s.ImportLineups(ctx, f)
	if err != nil || got[0].Channels != 2 || got[0].LeftOut != (LeftOut{Logos: 1}) {
		t.Fatalf("imported %+v, %v", got, err)
	}
	if a, b := entryIn(t, s, got[0].ID, "a").LogoByHand, entryIn(t, s, got[0].ID, "b").LogoByHand; a == nil || *a != picture(pack, "uk/a.png") || b != nil {
		t.Errorf("imported the logos %v and %v", a, b)
	}
}

// TestSharedLogos checks the switch that takes a logo that many of a
// source's channels share for a placeholder (D185): it comes after every
// other logo, and stays where there is none.
func TestSharedLogos(t *testing.T) {
	if sharedPictureText != strconv.Itoa(SharedPicture) {
		t.Fatal("the queries count to another number")
	}
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	second, err := s.AddSource(ctx, source.Settings{Name: "one", URL: "http://provider.example/one.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	const shared, few = "http://own.example/none.png", "http://own.example/family.png"
	list := func(prefix string, n, m int) []CatalogChannel {
		var names []string
		for i := range n + m {
			names = append(names, prefix+strconv.Itoa(i)+"/News")
		}
		chs := grouped(names...)
		for i := range chs {
			chs[i].Logo = shared
			if i >= n {
				chs[i].Logo = few
			}
		}
		return chs
	}
	apply(t, s, src, at, list("m", SharedPicture, SharedPicture-1))
	apply(t, s, second, at, list("o", SharedPicture-1, 0))
	pack, err := s.AddLogoPack(ctx, "Made up", LogoPackFile{File: "x"}, at)
	if err != nil {
		t.Fatal(err)
	}
	var ms []LogoMatch
	for _, name := range []string{"m0", "m10", "o0"} {
		ms = append(ms, LogoMatch{ChannelID: entryNamed(t, s, name).ChannelID, PackID: pack, Address: picture(pack, name), How: LogoByNameAlone})
	}
	if _, err := s.SetLogoMatches(ctx, ms, nil); err != nil {
		t.Fatal(err)
	}
	show := func(when string, want map[string]string) {
		t.Helper()
		for name, logo := range want {
			if got := entryNamed(t, s, name).Logo; got != logo {
				t.Errorf("%s: %s shows %q, want %q", when, name, got, logo)
			}
		}
	}
	own := map[string]string{"m0": shared, "m1": shared, "m10": few, "o0": shared}
	show("at first", own)
	if n, err := s.SharedLogos(ctx); err != nil || n != SharedPicture {
		t.Errorf("%d channels share a logo, %v", n, err)
	}
	if on, err := s.LogoPlaceholders(ctx); err != nil || on {
		t.Errorf("shared logos are placeholders at first: %v, %v", on, err)
	}
	if err := s.SetLogoPlaceholders(ctx, true); err != nil {
		t.Fatal(err)
	}
	for _, first := range []string{LogosFromSource, LogosFromGuide} {
		if err := s.SetLogoSource(ctx, first); err != nil {
			t.Fatal(err)
		}
		show(first+" first", map[string]string{"m0": picture(pack, "m0"), "m1": shared, "m10": few, "o0": shared})
	}
	if info, err := s.EntryLogoInfo(ctx, DefaultLineupID, entryNamed(t, s, "m1").EntryID); err != nil || info.From != LogoFromSource || !info.Shared {
		t.Errorf("m1's logo %+v, %v", info, err)
	}
	// Those left with it are on the list of channels without a logo.
	cs, total, err := s.LogoChannels(ctx, ShowWithoutLogo, "", 0, 100)
	if err != nil || total != SharedPicture-1 || len(cs) != total || !cs[0].Placeholder || cs[0].Name != "m1" {
		t.Errorf("without a logo: %d, %+v, %v", total, cs, err)
	}
	if err := s.SetLogoPlaceholders(ctx, false); err != nil {
		t.Fatal(err)
	}
	show("off again", own)

	// The index finds them without reading every channel.
	var plan []string
	rows, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT "+sharedLogoSQL+" FROM channels c JOIN sources s ON s.id = c.source_id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if text := strings.Join(plan, "\n"); !strings.Contains(text, "channels_shared_logo (source_id=? AND logo=?)") {
		t.Errorf("the index is not used:\n%s", text)
	}
}

// TestLogoChannels checks the lists of channels by where their logos come
// from (D185).
func TestLogoChannels(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	chs := grouped("own/News", "none one/News", "none two/Sport", "alone/News", "named/News", "address/News", "nothing/News", "picked/News", "hidden/News")
	chs[0].Logo = "http://own.example/own.png"
	apply(t, s, src, at, chs)
	pack, err := s.AddLogoPack(ctx, "Made up", LogoPackFile{File: "x"}, at)
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]LineupChannel{}
	for _, c := range chs {
		id[c.Name] = entryNamed(t, s, c.Name)
	}
	if _, err := s.SetLogoMatches(ctx, []LogoMatch{
		{ChannelID: id["alone"].ChannelID, PackID: pack, Address: picture(pack, "alone.png"), How: LogoByNameAlone},
		{ChannelID: id["named"].ChannelID, PackID: pack, Address: picture(pack, "named.png"), How: LogoByName}}, nil); err != nil {
		t.Fatal(err)
	}
	for name, logo := range map[string]string{"address": "http://hand.example/a.png", "nothing": "", "picked": picture(pack, "picked.png")} {
		if err := s.SetEntryLogo(ctx, DefaultLineupID, id[name].EntryID, &logo); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetEntriesVisibility(ctx, DefaultLineupID, []int64{id["hidden"].EntryID}, Hidden); err != nil {
		t.Fatal(err)
	}
	names := func(show, find string, offset, limit int) string {
		t.Helper()
		cs, total, err := s.LogoChannels(ctx, show, find, offset, limit)
		if err != nil {
			t.Fatal(err)
		}
		out := strconv.Itoa(total)
		for _, c := range cs {
			out += " " + strings.ReplaceAll(c.Name, " ", "-")
		}
		return out
	}
	for _, tt := range []struct {
		show, find    string
		offset, limit int
		want          string
	}{
		{ShowWithoutLogo, "", 0, 10, "2 none-one none-two"},
		{ShowWithoutLogo, "", 1, 1, "2 none-two"},
		{ShowWithoutLogo, "TWO", 0, 10, "1 none-two"},
		{ShowByName, "", 0, 10, "1 alone"},
		{ShowByHand, "", 0, 10, "3 address nothing picked"},
		{ShowAll, "", 0, 10, "8 own none-one none-two alone named address nothing picked"},
	} {
		if got := names(tt.show, tt.find, tt.offset, tt.limit); got != tt.want {
			t.Errorf("%s %q from %d: %s, want %s", tt.show, tt.find, tt.offset, got, tt.want)
		}
	}
	if _, _, err := s.LogoChannels(ctx, "some", "", 0, 10); err == nil {
		t.Error("a list that is not one")
	}
	if n, err := s.LogoChannelCounts(ctx); err != nil || !reflect.DeepEqual(n, map[string]int{ShowWithoutLogo: 2, ShowByName: 1, ShowByHand: 3}) {
		t.Errorf("the counts %v, %v", n, err)
	}
	c, err := s.LogoChannel(ctx, id["picked"].EntryID)
	if err != nil || c.Name != "picked" || c.Pack != "Made up" || c.PackID != pack || c.ByHand == nil || c.Lineup != "Default" || c.Lineups != 1 ||
		c.Match.Name != "picked" || c.Match.Category != "News" || c.OwnID != 0 {
		t.Errorf("one channel %+v, %v", c, err)
	}
	if c, err := s.LogoChannel(ctx, id["hidden"].EntryID); err != nil || c.Name != "hidden" {
		t.Errorf("a hidden channel %+v, %v", c, err)
	}
	if _, err := s.LogoChannel(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("a channel that is not there: %v", err)
	}
	// In two lineups, a channel without a logo is listed once, and each
	// choice by hand of its own.
	kids, err := s.CopyLineup(ctx, DefaultLineupID, "Kids")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetEntryLogo(ctx, DefaultLineupID, id["none two"].EntryID, new("")); err != nil {
		t.Fatal(err)
	}
	if got := names(ShowWithoutLogo, "", 0, 10) + "; " + names(ShowByHand, "", 0, 10); got != "2 none-one none-two; 4 none-two address nothing picked" {
		t.Errorf("in two lineups: %s", got)
	}
	cs, _, err := s.LogoChannels(ctx, ShowWithoutLogo, "", 0, 10)
	if err != nil || cs[0].Listed != 2 || cs[0].LineupID != DefaultLineupID || cs[1].Listed != 1 || cs[1].LineupID != kids || cs[1].Lineup != "Kids" {
		t.Errorf("without a logo %+v, %v", cs, err)
	}
	if cs, _, err = s.LogoChannels(ctx, ShowByHand, "", 0, 10); err != nil || cs[0].Listed != 1 || cs[1].Listed != 2 || cs[1].LineupID != DefaultLineupID {
		t.Errorf("by hand %+v, %v", cs, err)
	}
	if n, err := s.LogoChannelCounts(ctx); err != nil || !reflect.DeepEqual(n, map[string]int{ShowWithoutLogo: 2, ShowByName: 1, ShowByHand: 4}) {
		t.Errorf("the counts in two lineups %v, %v", n, err)
	}
	own, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Mine", Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := s.LogoChannel(ctx, entryNamed(t, s, "Mine").EntryID); err != nil || c.OwnID != own {
		t.Errorf("a channel of the household's own %+v, %v", c, err)
	}
}
