// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/lineupfile"
	"overscan.gureet.ca/internal/rules"
)

// blend makes a store with the sources one and two, and a lineup with the
// group Granite, which takes the category UK of one and the category
// Britain of two. Both sources have Harbour News.
func blend(t *testing.T) (s *Store, ids map[string]int64, lineup, group int64) {
	t.Helper()
	s = openTest(t, newPath(t))
	ctx := context.Background()
	ids = addSources(t, s, testSource("one", 1, NumbersPlaylist), testSource("two", 1, NumbersPlaylist))
	blendRead(t, s, ids)
	lineup, err := s.NewLineup(ctx, "Ours")
	if err != nil {
		t.Fatal(err)
	}
	if group, err = s.CreateLineupGroup(ctx, lineup, "Granite"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroupCategories(ctx, lineup, group, []CategoryRef{{ids["one"], "UK"}, {ids["two"], "Britain"}}); err != nil {
		t.Fatal(err)
	}
	return s, ids, lineup, group
}

var blendAt = time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)

func blendRead(t *testing.T, s *Store, ids map[string]int64) {
	t.Helper()
	apply(t, s, ids["one"], blendAt, grouped("UK | Harbour News/UK", "UK | Harbour News HD/UK", "UK | Meadow/UK", "US | Quarry/US"))
	apply(t, s, ids["two"], blendAt, grouped("UK: Harbour News/Britain", "Lantern (UK)/Britain", "Quarry/States"))
}

// setGroup gives a group, or with group 0 its lineup, settings.
func setGroup(t *testing.T, s *Store, lineup, group int64, set GroupSettings) {
	t.Helper()
	if err := s.ChangeGroupSettings(context.Background(), lineup, group, func(g *GroupSettings) { *g = set }); err != nil {
		t.Fatal(err)
	}
}

func shows(t *testing.T, s *Store, lineup int64, when string, want ...string) {
	t.Helper()
	if got := shownIn(t, s, lineup); !slices.Equal(got, want) {
		t.Errorf("%s: the lineup shows\n%q\nwant\n%q", when, got, want)
	}
}

// backedBy checks the backups that rules and settings give a channel, all
// by the names that their sources give them.
func backedBy(t *testing.T, s *Store, lineup int64, channel string, want ...string) {
	t.Helper()
	list, err := s.EntryRuleBackups(context.Background(), lineup, entryIn(t, s, lineup, channel).ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range list {
		var name string
		if err := s.db.QueryRow("SELECT name FROM channels WHERE id = ?", b.ChannelID).Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the backups of %s: %q, want %q", channel, got, want)
	}
}

// A group takes texts out of its channels' names and puts the short name of
// their source before them; a name set by hand stays as it is; and all of
// it goes when the settings go (D186).
func TestGroupNames(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	plain := []string{"1 UK | Harbour News Granite", "2 UK | Harbour News HD Granite", "3 UK | Meadow Granite",
		"4 UK: Harbour News Granite", "5 Lantern (UK) Granite"}
	shows(t, s, lineup, "at first", plain...)

	setGroup(t, s, lineup, group, GroupSettings{Names: &rules.Names{Remove: []string{"UK |", "UK:", "(UK)"}}})
	clean := []string{"1 Harbour News Granite", "2 Harbour News HD Granite", "3 Meadow Granite", "4 Harbour News Granite", "5 Lantern Granite"}
	shows(t, s, lineup, "with texts taken out", clean...)
	if e := entryIn(t, s, lineup, "UK | Meadow"); e.Name != "Meadow" || e.ChannelName != "UK | Meadow" {
		t.Errorf("Meadow's entry: %+v", e)
	}

	// A source without a short name goes by its name.
	setGroup(t, s, lineup, group, GroupSettings{Names: &rules.Names{Remove: []string{"UK |", "UK:", "(UK)"}, Prefix: true}})
	if err := s.SetSourceShortName(ctx, ids["one"], " ON "); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameEntry(ctx, lineup, entryIn(t, s, lineup, "UK | Meadow").ID, "Our Meadow"); err != nil {
		t.Fatal(err)
	}
	prefixed := []string{"1 ON | Harbour News Granite", "2 ON | Harbour News HD Granite", "3 Our Meadow Granite",
		"4 two | Harbour News Granite", "5 two | Lantern Granite"}
	shows(t, s, lineup, "with the sources' short names", prefixed...)
	if src, err := s.Source(ctx, ids["one"]); err != nil || src.ShortName != "ON" {
		t.Errorf("one's short name: %q, %v", src.ShortName, err)
	}

	// A source's new name shows at once, and a read keeps it all.
	src, err := s.Source(ctx, ids["two"])
	if err != nil {
		t.Fatal(err)
	}
	settings := src.Settings()
	settings.Name = "second"
	if err := s.UpdateSource(ctx, ids["two"], settings); err != nil {
		t.Fatal(err)
	}
	blendRead(t, s, ids)
	for i := range prefixed {
		prefixed[i] = strings.Replace(prefixed[i], "two |", "second |", 1)
	}
	shows(t, s, lineup, "after a rename and a read", prefixed...)

	// The household's lineup never changed.
	if got := shownIn(t, s, DefaultLineupID); !strings.HasPrefix(got[0], "1 UK | Harbour News ") {
		t.Errorf("the household's lineup shows %q", got)
	}
	if err := s.RenameEntry(ctx, lineup, entryIn(t, s, lineup, "UK | Meadow").ID, ""); err != nil {
		t.Fatal(err)
	}
	setGroup(t, s, lineup, group, GroupSettings{})
	shows(t, s, lineup, "without settings", plain...)
}

// Group 0 stands for the lineup: its settings hold for the groups that
// have none of their own, for names and for failover apart (D186).
func TestLineupSettingsHoldForItsGroups(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	states, err := s.CreateLineupGroup(ctx, lineup, "States")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroupCategories(ctx, lineup, states, []CategoryRef{{ids["one"], "US"}, {ids["two"], "States"}}); err != nil {
		t.Fatal(err)
	}
	setGroup(t, s, lineup, 0, GroupSettings{Names: &rules.Names{Remove: []string{"US |", "UK |", "UK:"}},
		Failover: &rules.Failover{Copies: rules.ByWholeName, Sources: []int64{ids["two"]}}})
	shows(t, s, lineup, "the lineup's own", "2 Harbour News HD Granite", "3 Meadow Granite", "4 Harbour News Granite",
		"5 Lantern (UK) Granite", "7 Quarry States")
	backedBy(t, s, lineup, "Quarry", "US | Quarry")

	// One group keeps its names, but fails over as the lineup says.
	setGroup(t, s, lineup, states, GroupSettings{Names: &rules.Names{}})
	shows(t, s, lineup, "a group that keeps its names", "2 Harbour News HD Granite", "3 Meadow Granite", "4 Harbour News Granite",
		"5 Lantern (UK) Granite", "6 US | Quarry States", "7 Quarry States")
	setGroup(t, s, lineup, states, GroupSettings{Failover: &rules.Failover{Copies: rules.NoCopies, Sources: []int64{ids["one"]}}})
	shows(t, s, lineup, "a group that does not fail over", "2 Harbour News HD Granite", "3 Meadow Granite", "4 Harbour News Granite",
		"5 Lantern (UK) Granite", "6 Quarry States", "7 Quarry States")

	groups, err := s.LineupGroups(ctx, lineup)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if f := g.Settings.Failover; g.ID == states && (f == nil || f.On() || !slices.Equal(f.Sources, []int64{ids["one"]})) ||
			g.ID == group && (g.Settings != GroupSettings{} || g.Backed != 1) {
			t.Errorf("the group %s: %+v", g.Name, g)
		}
	}
	lineups, err := s.Lineups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lineups {
		if l.ID == lineup && (!l.Settings.ChangesNames() || !l.Settings.FailsOver()) || l.ID != lineup && l.Settings != (GroupSettings{}) {
			t.Errorf("the lineup %s: %+v", l.Name, l.Settings)
		}
	}
}

// Each group's channels with the same name are one channel, which plays its
// sources in that group's order (D186).
func TestGroupFailover(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	names := &rules.Names{Remove: []string{"UK |", "UK:"}, Prefix: true}
	exact := rules.Failover{Copies: rules.ByWholeName, Sources: []int64{ids["two"], ids["one"]}}
	setGroup(t, s, lineup, group, GroupSettings{Names: names, Failover: &exact})
	shows(t, s, lineup, "two first", "2 one | Harbour News HD Granite", "3 one | Meadow Granite", "4 two | Harbour News Granite",
		"5 two | Lantern (UK) Granite")
	backedBy(t, s, lineup, "UK: Harbour News", "UK | Harbour News")
	if e := entryIn(t, s, lineup, "UK | Harbour News"); !e.RuleHidden || e.MergedInto != "two | Harbour News" {
		t.Errorf("the copy: %+v", e)
	}
	p, err := s.PlayableEntry(ctx, entryIn(t, s, lineup, "UK: Harbour News").ID)
	if err != nil || len(p.Backups) != 1 || p.Backups[0].StreamURL != "http://streams.example/UK | Harbour News" {
		t.Errorf("it plays %+v, %v", p.Backups, err)
	}

	// The other order, and with HD a copy too, which is preferred among a
	// source's own.
	setGroup(t, s, lineup, group, GroupSettings{Names: names,
		Failover: &rules.Failover{Copies: rules.ByName, Sources: []int64{ids["one"]}, Prefer: "HD"}})
	shows(t, s, lineup, "one first", "2 one | Harbour News HD Granite", "3 one | Meadow Granite", "5 two | Lantern (UK) Granite")
	backedBy(t, s, lineup, "UK | Harbour News HD", "UK | Harbour News", "UK: Harbour News")

	// The copy hidden by hand gives way at once; one shown by hand stays.
	hd := entryIn(t, s, lineup, "UK | Harbour News HD").ID
	if err := s.SetEntriesVisibility(ctx, lineup, []int64{hd}, Hidden); err != nil {
		t.Fatal(err)
	}
	shows(t, s, lineup, "HD hidden by hand", "1 one | Harbour News Granite", "3 one | Meadow Granite", "5 two | Lantern (UK) Granite")
	backedBy(t, s, lineup, "UK | Harbour News", "UK: Harbour News", "UK | Harbour News HD")
	if err := s.SetEntriesVisibility(ctx, lineup, []int64{hd}, AsGroup); err != nil {
		t.Fatal(err)
	}

	// A name set by hand makes a channel another's copy.
	if err := s.RenameEntry(ctx, lineup, entryIn(t, s, lineup, "Lantern (UK)").ID, "meadow"); err != nil {
		t.Fatal(err)
	}
	backedBy(t, s, lineup, "UK | Meadow", "Lantern (UK)")
	if err := s.RenameEntry(ctx, lineup, entryIn(t, s, lineup, "Lantern (UK)").ID, ""); err != nil {
		t.Fatal(err)
	}

	// A source that is off gives way at once, and takes its place again.
	if err := s.SetSourceEnabled(ctx, ids["one"], false); err != nil {
		t.Fatal(err)
	}
	shows(t, s, lineup, "one off", "4 two | Harbour News Granite", "5 two | Lantern (UK) Granite")
	if err := s.SetSourceEnabled(ctx, ids["one"], true); err != nil {
		t.Fatal(err)
	}
	shows(t, s, lineup, "one on again", "2 one | Harbour News HD Granite", "3 one | Meadow Granite", "5 two | Lantern (UK) Granite")

	// A source that is gone leaves the order, and its copies with it.
	if err := s.DeleteSource(ctx, ids["one"]); err != nil {
		t.Fatal(err)
	}
	shows(t, s, lineup, "one gone", "4 two | Harbour News Granite", "5 two | Lantern (UK) Granite")
	groups, err := s.LineupGroups(ctx, lineup)
	if err != nil || len(groups) != 1 || len(groups[0].Settings.Failover.Sources) != 0 || groups[0].Settings.Failover.Prefer != "HD" {
		t.Errorf("the group after one is gone: %+v, %v", groups, err)
	}
}

// Channels keep apart in different groups, and take a group's settings when
// they, or their category, move to it (D186).
func TestGroupSettingsFollowTheGroup(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	other, err := s.CreateLineupGroup(ctx, lineup, "Other")
	if err != nil {
		t.Fatal(err)
	}
	both := GroupSettings{Names: &rules.Names{Remove: []string{"UK |", "UK:"}}, Failover: &rules.Failover{Copies: rules.ByWholeName}}
	setGroup(t, s, lineup, group, both)
	copied := entryIn(t, s, lineup, "UK: Harbour News").ID
	backedBy(t, s, lineup, "UK | Harbour News", "UK: Harbour News")
	if err := s.SetEntriesGroup(ctx, lineup, []int64{copied}, other); err != nil {
		t.Fatal(err)
	}
	shows(t, s, lineup, "a copy in another group", "1 Harbour News Granite", "2 Harbour News HD Granite", "3 Meadow Granite",
		"4 UK: Harbour News Other", "5 Lantern (UK) Granite")
	backedBy(t, s, lineup, "UK | Harbour News")
	if err := s.SetEntriesGroup(ctx, lineup, []int64{copied}, 0); err != nil {
		t.Fatal(err)
	}
	backedBy(t, s, lineup, "UK | Harbour News", "UK: Harbour News")

	if err := s.SetGroupCategories(ctx, lineup, other, []CategoryRef{{ids["two"], "Britain"}}); err != nil {
		t.Fatal(err)
	}
	shows(t, s, lineup, "a category in another group", "1 Harbour News Granite", "2 Harbour News HD Granite", "3 Meadow Granite",
		"4 UK: Harbour News Other", "5 Lantern (UK) Other")
	if err := s.MergeLineupGroup(ctx, lineup, other, group); err != nil {
		t.Fatal(err)
	}
	backedBy(t, s, lineup, "UK | Harbour News", "UK: Harbour News")

	// A copy of the lineup does the same.
	twin, err := s.CopyLineup(ctx, lineup, "Twin")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := shownIn(t, s, twin), shownIn(t, s, lineup); !reflect.DeepEqual(got, want) {
		t.Errorf("the copy shows %q, want %q", got, want)
	}
	backedBy(t, s, twin, "UK | Harbour News", "UK: Harbour News")
}

// A group's settings run after the lineup's rules: on the names and groups
// that those leave, and with its own order among copies that a merge rule
// found, whose other backups stay (D186).
func TestGroupSettingsAfterRules(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	for _, r := range []rules.Rule{
		{Match: rules.Match{Name: "Lantern*"}, Action: rules.Rename, Name: "UK | Meadow (UK)"},
		{Match: rules.Match{Name: "*Quarry"}, Action: rules.Regroup, Group: "Granite"},
		{Action: rules.Merge, Copies: rules.ByName, Sources: []int64{ids["one"]}, Replace: "/^UK *[:|] *| [(]UK[)]$/"},
	} {
		if _, err := s.AddLineupRule(ctx, lineup, r); err != nil {
			t.Fatal(err)
		}
	}
	shows(t, s, lineup, "with rules only", "1 UK | Harbour News Granite", "3 UK | Meadow Granite",
		"5 UK | Meadow (UK) Granite")
	backedBy(t, s, lineup, "UK | Harbour News", "UK | Harbour News HD", "UK: Harbour News")

	setGroup(t, s, lineup, group, GroupSettings{Names: &rules.Names{Remove: []string{"UK |", "UK:", "(UK)"}},
		Failover: &rules.Failover{Copies: rules.ByWholeName, Sources: []int64{ids["two"]}}})
	shows(t, s, lineup, "with the group's order", "4 Harbour News Granite", "5 Meadow Granite")
	backedBy(t, s, lineup, "UK: Harbour News", "UK | Harbour News", "UK | Harbour News HD")
	backedBy(t, s, lineup, "Lantern (UK)", "UK | Meadow")

	// Copies of a channel in another group stay its copies.
	other, err := s.CreateLineupGroup(ctx, lineup, "Basalt")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroupCategories(ctx, lineup, other, []CategoryRef{{ids["one"], "US"}, {ids["two"], "States"}}); err != nil {
		t.Fatal(err)
	}
	list, err := s.LineupRules(ctx, lineup)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list[1:] {
		if err := s.RemoveLineupRule(ctx, lineup, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddLineupRule(ctx, lineup, rules.Rule{Match: rules.Match{Name: "/Quarry|UK . Meadow/"}, Action: rules.Merge,
		Copies: rules.ByName, Sources: []int64{ids["one"]}, Replace: "/.*/", With: "Quarry"}); err != nil {
		t.Fatal(err)
	}
	set := GroupSettings{Names: &rules.Names{Remove: []string{"US |"}}, Failover: &rules.Failover{Copies: rules.ByWholeName}}
	setGroup(t, s, lineup, other, set)
	shows(t, s, lineup, "with copies in another group", "2 Harbour News HD Granite", "4 Harbour News Granite", "5 Meadow Granite")
	if p, err := s.PreviewGroupSettings(ctx, lineup, other, set, nil); err != nil || len(p.Channels) != 0 || p.Copies != 2 {
		t.Errorf("the other group's preview: %+v, %v", p, err)
	}
}

// A preview shows what settings would do and keeps nothing (D186).
func TestPreviewGroupSettings(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	before := shownIn(t, s, lineup)
	set := GroupSettings{Names: &rules.Names{Remove: []string{"UK |", "UK:"}, Prefix: true},
		Failover: &rules.Failover{Copies: rules.ByName, Sources: []int64{ids["two"]}}}
	if err := s.SetEntriesVisibility(ctx, lineup, []int64{entryIn(t, s, lineup, "Lantern (UK)").ID}, Hidden); err != nil {
		t.Fatal(err)
	}
	got, err := s.PreviewGroupSettings(ctx, lineup, group, set, map[int64]string{ids["two"]: "2"})
	if err != nil || got.Copies != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	type line struct {
		name, channel string
		source        int64
		hidden        bool
		backups       string
	}
	var lines []line
	for _, p := range got.Channels {
		var backups []string
		for _, b := range p.Backups {
			backups = append(backups, b.ChannelName)
			if b.SourceID != ids["one"] {
				t.Errorf("%s: a backup of source %d", p.Name, b.SourceID)
			}
		}
		lines = append(lines, line{p.Name, p.ChannelName, p.SourceID, p.Hidden, strings.Join(backups, ", ")})
	}
	if want := []line{{"one | Meadow", "UK | Meadow", ids["one"], false, ""},
		{"2 | Harbour News", "UK: Harbour News", ids["two"], false, "UK | Harbour News, UK | Harbour News HD"},
		{"2 | Lantern (UK)", "Lantern (UK)", ids["two"], true, ""}}; !reflect.DeepEqual(lines, want) {
		t.Errorf("the preview\n%+v\nwant\n%+v", lines, want)
	}
	shows(t, s, lineup, "after a preview", before[:4]...)

	// The whole lineup's, with the group's settings as they are.
	if got, err := s.PreviewGroupSettings(ctx, lineup, 0, GroupSettings{Names: &rules.Names{Remove: []string{"UK |"}}}, nil); err != nil ||
		len(got.Channels) != 5 || got.Channels[2].Name != "Meadow" || got.Channels[2].GroupID != group || got.Copies != 0 {
		t.Errorf("the lineup's preview: %+v, %v", got, err)
	}

	// Saved, they do what the preview said, but for the short name.
	setGroup(t, s, lineup, group, set)
	shows(t, s, lineup, "saved", "3 one | Meadow Granite", "4 two | Harbour News Granite")

	var bad *rules.Error
	if _, err := s.PreviewGroupSettings(ctx, lineup, group, GroupSettings{Names: &rules.Names{Remove: []string{"/(/"}}}, nil); !errors.As(err, &bad) {
		t.Errorf("a preview of a mistake: %v", err)
	}
	if _, err := s.PreviewGroupSettings(ctx, DefaultLineupID, group, set, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("a preview of another lineup's group: %v", err)
	}
}

// Settings that cannot be are refused, and change nothing.
func TestGroupSettingsRefused(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	var bad *rules.Error
	for name, set := range map[string]GroupSettings{
		"a text that is no expression": {Names: &rules.Names{Remove: []string{"/(/"}}},
		"too many texts":               {Names: &rules.Names{Remove: strings.Fields(strings.Repeat("a b c d e f g ", 1) + "h i j k l m n o p q r s t u")}},
		"copies of nothing known":      {Failover: &rules.Failover{Copies: "logo"}},
		"a source that is not there":   {Failover: &rules.Failover{Copies: rules.ByName, Sources: []int64{99}}},
		"a source twice":               {Failover: &rules.Failover{Copies: rules.ByName, Sources: []int64{ids["one"], ids["one"]}}},
	} {
		if err := s.ChangeGroupSettings(ctx, lineup, group, func(g *GroupSettings) { *g = set }); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"no lineup":              s.ChangeGroupSettings(ctx, 99, 0, func(*GroupSettings) {}),
		"another lineup's group": s.ChangeGroupSettings(ctx, DefaultLineupID, group, func(*GroupSettings) {}),
		"no source":              s.SetSourceShortName(ctx, 99, "X"),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.SetSourceShortName(ctx, ids["one"], strings.Repeat("x", rules.MaxShortName+1)); !errors.As(err, &bad) {
		t.Errorf("a long short name: %v", err)
	}
	if groups, err := s.LineupGroups(ctx, lineup); err != nil || len(groups) != 1 || groups[0].Settings != (GroupSettings{}) {
		t.Errorf("the group after the mistakes: %+v, %v", groups, err)
	}
}

// A preview offers what many of the names start with, until its settings
// take it out (D186).
func TestPreviewStarts(t *testing.T) {
	s, _, lineup, group := blend(t)
	ctx := context.Background()
	want := []rules.Start{{Text: "UK |", Names: 3}}
	for _, id := range []int64{group, 0} {
		if got, err := s.PreviewGroupSettings(ctx, lineup, id, GroupSettings{Names: &rules.Names{Prefix: true}}, nil); err != nil ||
			!reflect.DeepEqual(got.Starts, want) {
			t.Errorf("group %d's starts: %+v, %v", id, got.Starts, err)
		}
	}
	if got, err := s.PreviewGroupSettings(ctx, lineup, group, GroupSettings{Names: &rules.Names{Remove: []string{"UK |"}}}, nil); err != nil ||
		len(got.Starts) != 0 {
		t.Errorf("the group's starts without them: %+v, %v", got.Starts, err)
	}
}

// The lineup's own settings hold for its channels in no group too, but not
// for those that no group of a lineup of its own groups takes (D186).
func TestLineupSettingsWithoutAGroup(t *testing.T) {
	s, main, at := lineupSetup(t)
	ctx := context.Background()
	apply(t, s, main, at, grouped("UK | Loose", "UK | Alpha/News"))
	id, err := s.NewLineup(ctx, "Ours")
	if err != nil {
		t.Fatal(err)
	}
	for _, lineup := range []int64{DefaultLineupID, id} {
		setGroup(t, s, lineup, 0, GroupSettings{Names: &rules.Names{Remove: []string{"UK |"}}})
	}
	shows(t, s, DefaultLineupID, "the household's lineup", "1 Loose ", "2 Alpha News")
	var named int
	if err := s.db.QueryRow("SELECT count(*) FROM lineup_entries WHERE lineup_id = ? AND rule_name IS NOT NULL", id).Scan(&named); err != nil || named != 0 {
		t.Errorf("%d names changed in a lineup that takes nothing, %v", named, err)
	}
}

// A lineup file holds the settings, with the sources by name, and an
// import does the same with them; a source that the server lacks leaves
// the order (D186).
func TestGroupSettingsInALineupFile(t *testing.T) {
	s, ids, lineup, group := blend(t)
	ctx := context.Background()
	setGroup(t, s, lineup, 0, GroupSettings{Names: &rules.Names{Remove: []string{"UK |"}, Prefix: true}})
	setGroup(t, s, lineup, group, GroupSettings{Names: &rules.Names{}, Failover: &rules.Failover{Copies: rules.ByName,
		Sources: []int64{ids["two"], ids["one"]}, Prefer: rules.Best}})
	f, err := s.ExportLineups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Lineups = slices.DeleteFunc(f.Lineups, func(l lineupfile.Lineup) bool { return l.Name != "Ours" })
	data, err := lineupfile.Marshal(f, "")
	if err != nil {
		t.Fatal(err)
	}
	if f, err = lineupfile.Parse(data); err != nil {
		t.Fatalf("%v in\n%s", err, data)
	}
	if g := f.Lineups[0].Groups[0]; f.Version != 6 || g.Names == nil || g.Names.Changes() ||
		!slices.Equal(g.Failover.SourceNames, []string{"two", "one"}) {
		t.Fatalf("the file\n%s", data)
	}
	f.Lineups[0].Groups[0].Failover.SourceNames = []string{"three", "two", "one"}
	got, err := s.ImportLineups(ctx, f)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, want := shownIn(t, s, got[0].ID), shownIn(t, s, lineup); !reflect.DeepEqual(got, want) {
		t.Errorf("the import shows %q, want %q", got, want)
	}
	groups, err := s.LineupGroups(ctx, got[0].ID)
	if err != nil || len(groups) != 1 || groups[0].Settings.Names == nil ||
		!slices.Equal(groups[0].Settings.Failover.Sources, []int64{ids["two"], ids["one"]}) {
		t.Errorf("the import's group: %+v, %v", groups, err)
	}
	lineups, err := s.Lineups(ctx)
	if err != nil || !lineups[len(lineups)-1].Settings.ChangesNames() {
		t.Errorf("the import's own settings: %+v, %v", lineups, err)
	}
}
