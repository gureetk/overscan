// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/rules"
)

// previewed is a rule's preview in short: how many channels it matches, how
// many of those would change, how many others would, and each channel's
// number, name, group and visibility before and after.
func previewed(t *testing.T, s *Store, id int64, r rules.Rule) []string {
	t.Helper()
	p, err := s.PreviewLineupRule(context.Background(), DefaultLineupID, id, r)
	if err != nil {
		t.Fatalf("preview %+v: %v", r, err)
	}
	out := []string{fmt.Sprint(p.Matches, p.Changed, p.Others)}
	short := func(e EntryState) string {
		text := fmt.Sprintf("%d %s %s", e.Number, e.Name, e.Group)
		if e.Hidden {
			text += " hidden"
		}
		if e.MergedInto != "" {
			text += " into " + e.MergedInto
		}
		if e.Copies > 0 {
			text += fmt.Sprintf(" copies %d", e.Copies)
		}
		return text
	}
	for _, c := range p.Changes {
		text := short(c.Before) + " -> " + short(c.After)
		if !c.Changes() {
			text = short(c.Before) + " stays"
		}
		if c.ByHand {
			text += ", by hand"
		}
		if !c.Matched {
			text += ", other"
		}
		out = append(out, text)
	}
	return out
}

// A rule's preview says what saving it does, and saves nothing (D196).
func TestPreviewLineupRule(t *testing.T) {
	s, src, at := lineupSetup(t)
	ctx := context.Background()
	apply(t, s, src, at, grouped("Alpha HD/News", "Bravo/News", "Alpha/News", "Delta/Sport"))
	if err := s.RenameEntry(ctx, DefaultLineupID, entryOf(t, s, "Bravo").ID, "Bravo One"); err != nil {
		t.Fatal(err)
	}
	if err := s.PinEntryNumber(ctx, DefaultLineupID, entryOf(t, s, "Bravo").ID, 2); err != nil {
		t.Fatal(err)
	}
	before := shown(t, s)
	groups, err := s.LineupGroups(ctx, DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}

	news := rules.Match{Group: "news"}
	for _, tt := range []struct {
		name string
		rule rules.Rule
		want []string
	}{
		{"only what it matches", rules.Rule{Match: news}, []string{"3 0 0", "1 Alpha HD News stays", "2 Bravo One News stays", "3 Alpha News stays"}},
		{"nothing", rules.Rule{Match: rules.Match{Name: "Zulu"}, Action: rules.Exclude}, []string{"0 0 0"}},
		{"hide", rules.Rule{Match: news, Action: rules.Exclude}, []string{"3 3 0", "1 Alpha HD News -> 1 Alpha HD News hidden",
			"2 Bravo One News -> 2 Bravo One News hidden", "3 Alpha News -> 3 Alpha News hidden"}},
		{"off", rules.Rule{Match: news, Action: rules.Exclude, Off: true}, []string{"3 0 0", "1 Alpha HD News stays", "2 Bravo One News stays",
			"3 Alpha News stays"}},
		{"rename", rules.Rule{Match: news, Action: rules.Rename, Replace: "a", With: "o"}, []string{"3 2 0", "1 Alpha HD News -> 1 olpho HD News",
			"3 Alpha News -> 3 olpho News", "2 Bravo One News stays, by hand"}},
		{"a new group", rules.Rule{Match: rules.Match{Name: "Delta"}, Action: rules.Regroup, Group: "Football"},
			[]string{"1 1 0", "4 Delta Sport -> 4 Delta Football"}},
		{"numbers that others hold", rules.Rule{Match: rules.Match{Name: "Delta"}, Action: rules.Renumber, From: 1},
			[]string{"1 1 1", "4 Delta Sport -> 1 Delta Sport", "1 Alpha HD News -> 4 Alpha HD News, other"}},
		{"numbers beside one kept", rules.Rule{Match: news, Action: rules.Renumber, From: 1},
			[]string{"3 0 0", "1 Alpha HD News stays", "2 Bravo One News stays, by hand", "3 Alpha News stays"}},
		{"merge", rules.Rule{Match: news, Action: rules.Merge, Copies: rules.ByName}, []string{"3 2 0", "1 Alpha HD News -> 1 Alpha HD News copies 1",
			"3 Alpha News -> 3 Alpha News hidden into Alpha HD", "2 Bravo One News stays"}},
	} {
		if got := previewed(t, s, 0, tt.rule); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s:\n%s\nwant\n%s", tt.name, strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
		}
	}

	// Nothing of it is kept.
	if got := shown(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("after the previews devices see %q, not %q", got, before)
	}
	if list, err := s.LineupRules(ctx, DefaultLineupID); err != nil || len(list) != 0 {
		t.Errorf("after the previews the lineup has the rules %+v, %v", list, err)
	}
	if after, err := s.LineupGroups(ctx, DefaultLineupID); err != nil || !reflect.DeepEqual(after, groups) {
		t.Errorf("after the previews the lineup has the groups %+v, %v, not %+v", after, err, groups)
	}

	// In place of a rule that is there, against what that one does now.
	id := addRule(t, s, rules.Rule{Match: news, Action: rules.Exclude})
	want := []string{"1 0 2", "1 Alpha HD News hidden stays", "2 Bravo One News hidden -> 2 Bravo One News, other", "3 Alpha News hidden -> 3 Alpha News, other"}
	if got := previewed(t, s, id, rules.Rule{Match: rules.Match{Quality: "HD"}, Action: rules.Exclude}); !reflect.DeepEqual(got, want) {
		t.Errorf("in place of a rule:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// What cannot be saved cannot be previewed.
	var bad *rules.Error
	for _, r := range []rules.Rule{{Action: rules.Rename}, {Match: rules.Match{Name: "/(/"}}, {Match: rules.Match{Source: 999}}, {Action: "nothing"}} {
		if _, err := s.PreviewLineupRule(ctx, DefaultLineupID, 0, r); !errors.As(err, &bad) {
			t.Errorf("preview %+v: %v", r, err)
		}
	}
	if _, err := s.PreviewLineupRule(ctx, DefaultLineupID, id+1, rules.Rule{Action: rules.Exclude}); !errors.Is(err, ErrNotFound) {
		t.Errorf("preview in place of a rule that is not there: %v", err)
	}
}
