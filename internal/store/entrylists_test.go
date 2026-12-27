// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/source"
)

// listed returns the names of a list's entries, in the lineup's order.
func listed(t *testing.T, s *Store, lineup int64, q EntryQuery) string {
	t.Helper()
	es, total, err := s.LineupEntries(context.Background(), lineup, q)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name)
	}
	if total != len(es) {
		t.Errorf("%+v: %d entries, but %d in all", q, len(es), total)
	}
	return strings.Join(names, ", ")
}

// TestEntryLists checks what is on each list of a lineup's entries (D188),
// how many each has, and what a row says that its channel lacks.
func TestEntryLists(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC)
	chs := grouped("Harbour News/News", "Meadow/News", "Quarry/News", "Lantern/Films", "Old Reel/Films", "Harbour Radio/Radio", "Harbour News HD/News")
	for i := range chs {
		if chs[i].Name != "Meadow" {
			chs[i].Logo = "http://logos.example/" + chs[i].Name + ".png"
		}
		chs[i].Radio = chs[i].Name == "Harbour Radio"
	}
	apply(t, s, src, at, chs)
	lineup := int64(DefaultLineupID)
	id := func(name string) int64 { return entryIn(t, s, lineup, name).ID }
	channel := func(name string) int64 { return entryIn(t, s, lineup, name).ChannelID }

	// Quarry's guide comes from its source; nobody wants one for Lantern.
	w, err := s.BeginGuide(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Harbour News", "Quarry"} {
		if err := w.Add(ctx, GuideProgramme{ChannelID: channel(name), Start: at, Stop: at.Add(time.Hour), Title: "Newsline"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(ctx, at, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGuideChoice(ctx, GuideChoice{ChannelID: channel("Lantern")}, at); err != nil {
		t.Fatal(err)
	}
	// Quarry failed, and Lantern waits to play again.
	for _, name := range []string{"Quarry", "Lantern"} {
		if err := s.NoteStreamFailed(ctx, channel(name), at); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetChannelsHeld(ctx, []int64{channel("Lantern")}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEntriesVisibility(ctx, lineup, []int64{id("Old Reel")}, Hidden); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddLineupRule(ctx, lineup, rules.Rule{Action: rules.Merge, Copies: rules.ByName}); err != nil {
		t.Fatal(err)
	}

	for list, want := range map[EntryList]string{
		"":             "Harbour News, Meadow, Quarry, Lantern, Old Reel, Harbour Radio, Harbour News HD",
		EntriesShown:   "Harbour News, Meadow, Quarry, Harbour Radio",
		EntriesFailing: "Quarry, Lantern",
		EntriesNoGuide: "Meadow",
		EntriesNoLogo:  "Meadow",
		EntriesHidden:  "Old Reel",
		EntriesCopies:  "Harbour News HD",
	} {
		if got := listed(t, s, lineup, EntryQuery{List: list}); got != want {
			t.Errorf("the list %q: %s, want %s", list, got, want)
		}
	}
	if n, err := s.CountEntries(ctx, lineup, nil); err != nil || n != (EntryCounts{Shown: 4, Failing: 2, NoGuide: 1, NoLogo: 1, Hidden: 1, Copies: 1, Held: 1}) {
		t.Errorf("the counts: %+v, %v", n, err)
	}
	films := entryIn(t, s, lineup, "Lantern").GroupID
	if n, err := s.CountEntries(ctx, lineup, &films); err != nil || n != (EntryCounts{Failing: 1, Hidden: 1, Held: 1}) {
		t.Errorf("the counts of a group: %+v, %v", n, err)
	}
	if got := listed(t, s, lineup, EntryQuery{Group: &films, List: EntriesHidden}); got != "Old Reel" {
		t.Errorf("a group's hidden entries: %s", got)
	}
	lacks, err := s.EntriesLacking(ctx, lineup, []int64{id("Harbour News"), id("Meadow"), id("Old Reel")})
	if err != nil || len(lacks) != 1 || lacks[id("Meadow")] != (EntryLacks{Guide: true, Logo: true}) {
		t.Errorf("what is lacking: %+v, %v", lacks, err)
	}
	if _, _, err := s.LineupEntries(ctx, lineup, EntryQuery{List: "odd"}); err == nil {
		t.Error("a list that there is not")
	}
	if _, err := s.EntriesLacking(ctx, lineup, nil); err != nil {
		t.Error(err)
	}

	// None at all chosen by hand is no logo missing, nor is a rule's.
	none := ""
	if err := s.SetEntryLogo(ctx, lineup, id("Meadow"), &none); err != nil {
		t.Fatal(err)
	}
	if got := listed(t, s, lineup, EntryQuery{List: EntriesNoLogo}); got != "" {
		t.Errorf("without a logo, once one chose none: %s", got)
	}
}

// TestEntriesByNumber checks that text of digits finds entries by the start
// of their numbers, and by their names.
func TestEntriesByNumber(t *testing.T) {
	s, src, _ := lineupSetup(t)
	var names []string
	for _, n := range []string{"Harbour News", "Meadow 1", "Meridian 24", "Quarry"} {
		names = append(names, n+"/News")
	}
	apply(t, s, src, time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC), grouped(names...))
	if got := listed(t, s, DefaultLineupID, EntryQuery{Text: "1"}); got != "Harbour News, Meadow 1" {
		t.Errorf("by 1: %s", got)
	}
	if got := listed(t, s, DefaultLineupID, EntryQuery{Text: "2"}); got != "Meadow 1, Meridian 24" {
		t.Errorf("by 2: %s", got)
	}
	if got := listed(t, s, DefaultLineupID, EntryQuery{Text: "meadow 1"}); got != "Meadow 1" {
		t.Errorf("by a name: %s", got)
	}
	if !slices.Equal([]bool{isNumber("12"), isNumber(""), isNumber("1a")}, []bool{true, false, false}) {
		t.Error("isNumber")
	}
}

// TestEntryPlace finds where an entry is in the order of a lineup's lists.
func TestEntryPlace(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, newPath(t))
	apply(t, s, addSources(t, s, source.Settings{Name: "main"})["main"], time.Now(), []CatalogChannel{{IdentityKey: "a", Name: "Alpha", Category: "News"}, {IdentityKey: "b", Name: "Bravo", Category: "Sports"},
		{IdentityKey: "c", Name: "Charlie", Category: "News"}, {IdentityKey: "d", Name: "Delta", Category: "Sports"}})
	all, _, err := s.LineupEntries(ctx, DefaultLineupID, EntryQuery{})
	if err != nil || len(all) != 4 {
		t.Fatalf("entries %+v, %v", all, err)
	}
	if err := s.SetEntriesVisibility(ctx, DefaultLineupID, []int64{all[1].ID}, Hidden); err != nil {
		t.Fatal(err)
	}
	for _, q := range []EntryQuery{{}, {List: EntriesShown}, {Group: &all[3].GroupID}, {Text: "a", List: EntriesShown}} {
		list, _, err := s.LineupEntries(ctx, DefaultLineupID, q)
		if err != nil {
			t.Fatal(err)
		}
		for i, e := range list {
			if n, err := s.EntryPlace(ctx, DefaultLineupID, q, e.ID); err != nil || n != i {
				t.Errorf("%s of %+v is at %d, %v, not %d", e.Name, q, n, err, i)
			}
		}
	}
	if _, err := s.EntryPlace(ctx, DefaultLineupID, EntryQuery{List: EntriesShown}, all[1].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a hidden one among those shown: %v", err)
	}
	if _, err := s.EntryPlace(ctx, DefaultLineupID, EntryQuery{List: "none"}, all[1].ID); err == nil {
		t.Error("a list that is none")
	}
}
