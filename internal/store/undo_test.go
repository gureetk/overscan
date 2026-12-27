// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/source"
)

// lineupState is all that shows of the first lineup, as text.
func lineupState(t *testing.T, s *Store) string {
	t.Helper()
	ctx := context.Background()
	es, _, err := s.LineupEntries(ctx, DefaultLineupID, EntryQuery{Untaken: true})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := s.LineupGroups(ctx, DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.LineupRules(ctx, DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	backups := map[int64][]EntryBackup{}
	for _, e := range es {
		if backups[e.ID], err = s.EntryBackups(ctx, DefaultLineupID, e.ID); err != nil {
			t.Fatal(err)
		}
	}
	names := map[int64]string{}
	sources, err := s.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range sources {
		names[src.ID] = src.ShortName
	}
	out, err := json.MarshalIndent([]any{es, groups, list, backups, names}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// undoable runs a change between two snapshots, and returns what it did.
func undoable(t *testing.T, s *Store, scope UndoScope, change func() error) *Undo {
	t.Helper()
	ctx := context.Background()
	snap, err := s.Snapshot(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := change(); err != nil {
		t.Fatal(err)
	}
	u, err := s.Since(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if u == nil {
		t.Fatal("the change did nothing")
	}
	return u
}

// undoLineup sets up a lineup that has something of everything.
func undoLineup(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openTest(t, newPath(t))
	ids := addSources(t, s, source.Settings{Name: "main"}, source.Settings{Name: "two"})
	at := time.Now()
	apply(t, s, ids["main"], at, grouped("Alpha HD/News", "Bravo/News", "Charlie/Sport", "Delta/Sport", "Echo/Films"))
	apply(t, s, ids["two"], at, grouped("Alpha/News", "Foxtrot/Films"))
	entry := func(name string) int64 { return entryOf(t, s, name).ID }
	for _, err := range []error{
		s.RenameEntry(ctx, DefaultLineupID, entry("Bravo"), "Bravo One"),
		s.SetEntriesVisibility(ctx, DefaultLineupID, []int64{entry("Charlie")}, Hidden),
		s.SetEntriesVisibility(ctx, DefaultLineupID, []int64{entry("Delta")}, Shown),
		s.SetEntriesLocked(ctx, DefaultLineupID, []int64{entry("Echo")}, true),
		s.PinEntryNumber(ctx, DefaultLineupID, entry("Foxtrot"), 40),
		s.SetEntryBackups(ctx, DefaultLineupID, entry("Echo"), []int64{entryOf(t, s, "Foxtrot").ChannelID, entryOf(t, s, "Delta").ChannelID}),
		s.SetEntriesGroup(ctx, DefaultLineupID, []int64{entry("Delta")}, entryOf(t, s, "Echo").GroupID),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// Whatever a change to a lineup did, taking it back leaves the lineup as it
// was (D197).
func TestTakeBackLineup(t *testing.T) {
	ctx := context.Background()
	s := undoLineup(t)
	id := func(name string) int64 { return entryOf(t, s, name).ID }
	group := func(name string) int64 { return groupOf(t, s, name).ID }
	all := func() []int64 {
		es, _, err := s.LineupEntries(ctx, DefaultLineupID, EntryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	yes := true
	var second int64
	for _, tt := range []struct {
		name   string
		change func() error
	}{
		{"hide them all", func() error { return s.SetEntriesVisibility(ctx, DefaultLineupID, all(), Hidden) }},
		{"show them as their groups are", func() error { return s.SetEntriesVisibility(ctx, DefaultLineupID, all(), AsGroup) }},
		{"move them", func() error { return s.SetEntriesGroup(ctx, DefaultLineupID, all(), group("Sport")) }},
		{"lock them", func() error { return s.SetEntriesLocked(ctx, DefaultLineupID, all(), true) }},
		{"repair them", func() error { return s.SetEntriesRepair(ctx, DefaultLineupID, all(), &yes) }},
		{"convert them", func() error { return s.SetEntriesTranscode(ctx, DefaultLineupID, all(), Transcode{Never: true}) }},
		{"hide them until they play", func() error {
			return s.SetChannelsHeld(ctx, []int64{entryOf(t, s, "Bravo").ChannelID, entryOf(t, s, "Echo").ChannelID}, true)
		}},
		{"other backups", func() error {
			return s.SetEntryBackups(ctx, DefaultLineupID, id("Echo"), []int64{entryOf(t, s, "Delta").ChannelID, entryOf(t, s, "Foxtrot").ChannelID})
		}},
		{"merge a group", func() error { return s.MergeLineupGroup(ctx, DefaultLineupID, group("News"), group("Sport")) }},
		{"merge the group that was made last", func() error { return s.MergeLineupGroup(ctx, DefaultLineupID, group("Films"), group("News")) }},
		{"hide a group", func() error { return s.SetLineupGroupHidden(ctx, DefaultLineupID, group("News"), true) }},
		{"swap two groups' names", func() error {
			a, b := group("News"), group("Sport")
			return s.SetLineupGroupNames(ctx, DefaultLineupID, map[int64]string{a: "Sport", b: "News"})
		}},
		{"number a group", func() error { return s.SetGroupNumbersFrom(ctx, DefaultLineupID, group("Films"), 2) }},
		{"sort a group", func() error { _, err := s.SortGroupByName(ctx, DefaultLineupID, group("News")); return err }},
		{"number a group by hand", func() error { _, err := s.NumberGroupFrom(ctx, DefaultLineupID, group("Films"), 1); return err }},
		{"a group's names and failover", func() error {
			return s.ChangeGroupSettings(ctx, DefaultLineupID, group("News"), func(set *GroupSettings) {
				set.Names, set.Failover = &rules.Names{Remove: []string{"HD"}, Prefix: true}, &rules.Failover{Copies: rules.ByName}
			})
		}},
		{"a source's short name", func() error { return s.SetSourceShortName(ctx, entryOf(t, s, "Bravo").SourceID, "MN") }},
		{"a rule that renames", func() error {
			_, err := s.AddLineupRule(ctx, DefaultLineupID, rules.Rule{Action: rules.Rename, Replace: "a", With: "o"})
			return err
		}},
		{"a rule that numbers", func() error {
			_, err := s.AddLineupRule(ctx, DefaultLineupID, rules.Rule{Action: rules.Renumber, From: 1, Match: rules.Match{Group: "Films"}})
			return err
		}},
		{"a rule that makes a group", func() error {
			_, err := s.AddLineupRule(ctx, DefaultLineupID, rules.Rule{Action: rules.Regroup, Group: "Everything"})
			return err
		}},
		{"a rule that merges", func() error {
			_, err := s.AddLineupRule(ctx, DefaultLineupID, rules.Rule{Action: rules.Merge, Copies: rules.ByName})
			return err
		}},
	} {
		before := lineupState(t, s)
		u := undoable(t, s, UndoScope{Lineup: DefaultLineupID}, tt.change)
		if tt.name != "sort a group" && lineupState(t, s) == before {
			t.Errorf("%s: nothing shows of it", tt.name)
		}
		if kept, err := s.TakeBack(ctx, u); err != nil || kept != 0 {
			t.Errorf("%s: %d kept, %v", tt.name, kept, err)
		}
		if after := lineupState(t, s); after != before {
			t.Errorf("%s: taken back, the lineup differs:\n%s", tt.name, firstDifference(before, after))
		}
	}

	// Rules, among rules.
	addRule(t, s, rules.Rule{Action: rules.Regroup, Group: "Late", Match: rules.Match{Name: "Echo"}})
	second = addRule(t, s, rules.Rule{Action: rules.Renumber, From: 100, Match: rules.Match{Group: "News"}})
	addRule(t, s, rules.Rule{Action: rules.Exclude, Match: rules.Match{Name: "Bravo"}})
	for _, tt := range []struct {
		name   string
		change func() error
	}{
		{"remove a rule", func() error { return s.RemoveLineupRule(ctx, DefaultLineupID, second) }},
		{"move a rule", func() error { return s.MoveLineupRule(ctx, DefaultLineupID, second, 1) }},
		{"change a rule", func() error { return s.SetLineupRule(ctx, DefaultLineupID, second, rules.Rule{Action: rules.Exclude}) }},
	} {
		before := lineupState(t, s)
		u := undoable(t, s, UndoScope{Lineup: DefaultLineupID}, tt.change)
		if kept, err := s.TakeBack(ctx, u); err != nil || kept != 0 {
			t.Errorf("%s: %d kept, %v", tt.name, kept, err)
		}
		if after := lineupState(t, s); after != before {
			t.Errorf("%s: taken back, the lineup differs:\n%s", tt.name, firstDifference(before, after))
		}
	}
}

// firstDifference returns the lines around the first difference of two
// texts.
func firstDifference(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	near := func(s string) string { return s[max(0, i-300):min(len(s), i+200)] }
	return near(a) + "\n-- and now --\n" + near(b)
}

// What somebody changed after stays as they left it, and what was made or
// taken since does not stand in the way (D197).
func TestTakeBackKeepsWhatCameAfter(t *testing.T) {
	ctx := context.Background()
	s := undoLineup(t)
	id := func(name string) int64 { return entryOf(t, s, name).ID }
	lineup := UndoScope{Lineup: DefaultLineupID}

	u := undoable(t, s, lineup, func() error {
		return s.SetEntriesVisibility(ctx, DefaultLineupID, []int64{id("Alpha HD"), id("Bravo"), id("Echo")}, Hidden)
	})
	if err := s.SetEntriesVisibility(ctx, DefaultLineupID, []int64{id("Bravo")}, Shown); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameEntry(ctx, DefaultLineupID, id("Echo"), "Echo One"); err != nil {
		t.Fatal(err)
	}
	if kept, err := s.TakeBack(ctx, u); err != nil || kept != 1 {
		t.Errorf("%d kept, %v; want 1", kept, err)
	}
	for name, want := range map[string]Visibility{"Alpha HD": AsGroup, "Bravo": Shown, "Echo": AsGroup, "Charlie": Hidden} {
		if e := entryOf(t, s, name); e.Visibility != want {
			t.Errorf("%s: %v, want %v", name, e.Visibility, want)
		}
	}
	if e := entryOf(t, s, "Echo"); e.Name != "Echo One" {
		t.Errorf("Echo lost the name that it got since: %q", e.Name)
	}

	// A group merged away comes back, though another group has its ID now;
	// and so do its categories.
	films := groupOf(t, s, "Films")
	u = undoable(t, s, lineup, func() error {
		return s.MergeLineupGroup(ctx, DefaultLineupID, films.ID, groupOf(t, s, "News").ID)
	})
	made, err := s.CreateLineupGroup(ctx, DefaultLineupID, "Later")
	if err != nil {
		t.Fatal(err)
	}
	if made != films.ID {
		t.Fatalf("the new group has the ID %d, not that of the one merged, %d", made, films.ID)
	}
	if kept, err := s.TakeBack(ctx, u); err != nil || kept != 0 {
		t.Errorf("%d kept, %v", kept, err)
	}
	if g := groupOf(t, s, "Films"); g.Channels != films.Channels || len(g.Categories) != len(films.Categories) || g.ID == films.ID {
		t.Errorf("Films came back as %+v, from %+v", g, films)
	}
	if g := groupOf(t, s, "Later"); g.ID != made || g.Channels != 0 {
		t.Errorf("the group made since: %+v", g)
	}

	// A number that another channel took since stays its own.
	before := entryOf(t, s, "Alpha HD").Number
	u = undoable(t, s, lineup, func() error { return s.PinEntryNumber(ctx, DefaultLineupID, id("Alpha HD"), 90) })
	if err := s.PinEntryNumber(ctx, DefaultLineupID, id("Charlie"), before); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeBack(ctx, u); err != nil {
		t.Fatal(err)
	}
	a, c := entryOf(t, s, "Alpha HD"), entryOf(t, s, "Charlie")
	if c.Number != before || !c.Pinned || a.Pinned || a.Number == 0 || a.Number == before {
		t.Errorf("Charlie has %d, pinned %t; Alpha HD has %d, pinned %t", c.Number, c.Pinned, a.Number, a.Pinned)
	}

	// A rule comes back before one that was added since.
	first := addRule(t, s, rules.Rule{Action: rules.Exclude, Match: rules.Match{Name: "Zulu"}})
	u = undoable(t, s, lineup, func() error { return s.RemoveLineupRule(ctx, DefaultLineupID, first) })
	addRule(t, s, rules.Rule{Action: rules.Include, Match: rules.Match{Name: "Zulu"}})
	if kept, err := s.TakeBack(ctx, u); err != nil || kept != 0 {
		t.Errorf("%d kept, %v", kept, err)
	}
	if list, err := s.LineupRules(ctx, DefaultLineupID); err != nil || len(list) != 2 || list[0].Action != rules.Exclude || list[1].Position != 2 {
		t.Errorf("the rules are %+v, %v", list, err)
	}

	// A group that the change made stays if something is in it since.
	u = undoable(t, s, lineup, func() error { _, err := s.CreateLineupGroup(ctx, DefaultLineupID, "Mine"); return err })
	if err := s.SetEntriesGroup(ctx, DefaultLineupID, []int64{id("Echo")}, groupOf(t, s, "Mine").ID); err != nil {
		t.Fatal(err)
	}
	if kept, err := s.TakeBack(ctx, u); err != nil || kept != 1 || groupOf(t, s, "Mine").Channels != 1 {
		t.Errorf("%d kept, %v", kept, err)
	}

	// Nothing changed, nothing to take back.
	snap, err := s.Snapshot(ctx, lineup)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := s.Since(ctx, snap); u != nil || err != nil {
		t.Errorf("nothing changed, and yet %+v, %v", u, err)
	}
}

// Shelves and titles go back too.
func TestTakeBackLibrary(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, newPath(t))
	src := addSources(t, s, source.Settings{Name: "main", Type: source.TypeXtream, Username: "viewer", Password: "fictional"})["main"]
	if _, err := s.ApplyLibrary(ctx, src, KindMovie, []LibraryCategory{{Key: "1", Name: "Drama"}, {Key: "2", Name: "Comedy"}, {Key: "3", Name: "Nature"}},
		[]LibraryTitle{{Key: "11", Category: "1", Name: "The Long Field"}, {Key: "12", Category: "2", Name: "Quiet Harbour"},
			{Key: "13", Category: "3", Name: "Paper Lanterns"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		shelves, err := s.LibraryShelves(ctx, KindMovie)
		if err != nil {
			t.Fatal(err)
		}
		titles, _, err := s.AdminTitles(ctx, TitleQuery{Kind: KindMovie}, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := json.MarshalIndent([]any{shelves, titles}, "", " ")
		return string(out)
	}
	shelves, err := s.LibraryShelves(ctx, KindMovie)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{shelves[0].Key, shelves[1].Key, shelves[2].Key}
	ids := titleIDs(t, s)
	if err := s.SetShelfHidden(ctx, KindMovie, keys[2], true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTitlesHidden(ctx, []int64{ids["Quiet Harbour"]}, true); err != nil {
		t.Fatal(err)
	}
	of := UndoScope{Shelves: KindMovie}
	titles := UndoScope{Titles: []int64{ids["Quiet Harbour"], ids["The Long Field"]}}
	for _, tt := range []struct {
		name   string
		scope  UndoScope
		change func() error
	}{
		{"another order", of, func() error { return s.PlaceShelves(ctx, KindMovie, []string{keys[2], keys[0], keys[1]}) }},
		{"a name", of, func() error { return s.RenameShelf(ctx, KindMovie, keys[0], "Dramas") }},
		{"show a shelf", of, func() error { return s.SetShelfHidden(ctx, KindMovie, keys[2], false) }},
		{"hide titles", titles, func() error { _, err := s.SetTitlesHidden(ctx, titles.Titles, true); return err }},
		{"show titles", titles, func() error { _, err := s.SetTitlesHidden(ctx, titles.Titles, false); return err }},
		{"lock titles", titles, func() error { _, err := s.SetTitlesLocked(ctx, titles.Titles, true); return err }},
	} {
		before := state()
		u := undoable(t, s, tt.scope, tt.change)
		if state() == before {
			t.Errorf("%s: nothing shows of it", tt.name)
		}
		if kept, err := s.TakeBack(ctx, u); err != nil || kept != 0 {
			t.Errorf("%s: %d kept, %v", tt.name, kept, err)
		}
		if after := state(); after != before {
			t.Errorf("%s: taken back, the library differs:\n%s", tt.name, firstDifference(before, after))
		}
	}
}
