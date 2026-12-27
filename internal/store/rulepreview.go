// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"overscan.gureet.ca/internal/rules"
)

// What a rule would do (D196). The rule is saved and the lineup's rules run,
// in a transaction that is then undone, and the lineup before and after are
// compared: a preview made any other way would differ from what saving the
// rule does sooner or later.

// RulePreview is what a lineup would be with a rule that nobody has saved.
type RulePreview struct {
	Matches int // the channels that the rule matches
	Changed int // of those, the ones that would change
	Others  int // the channels that would change though the rule does not match them
	// Changes are the channels that would change, then those that the rule
	// matches and leaves as they are, then the others that would change,
	// each in the lineup's order.
	Changes []RuleChange
}

// RuleChange is a channel of a rule's preview.
type RuleChange struct {
	EntryID     int64
	SourceID    int64
	ChannelName string // as its source names it
	Matched     bool   // the rule matches it
	// ByHand says that the administrator set by hand what the rule sets,
	// which wins.
	ByHand        bool
	Before, After EntryState
}

// Changes reports whether the channel would change.
func (c RuleChange) Changes() bool { return c.Before != c.After }

// EntryState is what a lineup's rules can change of an entry.
type EntryState struct {
	Number     int // 0 for none
	Name       string
	Group      string // "" for none
	Hidden     bool
	Logo       string // "" for none
	Guide      string // the channel whose guide it shows, "" for its own
	Shift      time.Duration
	MergedInto string // the channel that it is a copy of (D113), "" if none
	Copies     int    // the copies that play in its place when it does not start
}

// entryRow is an entry as a preview reads it.
type entryRow struct {
	id, source int64
	channel    rules.Channel
	state      EntryState
	// What the administrator set by hand.
	name, group, hidden, logo, guide, number bool
}

// byHand reports whether the administrator set what an action sets.
func (e entryRow) byHand(action string) bool {
	switch action {
	case rules.Rename:
		return e.name
	case rules.Regroup:
		return e.group
	case rules.Include, rules.Exclude, rules.Merge:
		return e.hidden
	case rules.Logo:
		return e.logo
	case rules.Guide:
		return e.guide
	case rules.Renumber:
		return e.number
	}
	return false
}

// entryRows reads the entries of a lineup that its sources list, in the
// lineup's order.
func entryRows(ctx context.Context, tx *sql.Tx, lineupID int64) ([]entryRow, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, c.source_id, COALESCE(k.name, ''), c.name, c.xmltv_id, COALESCE(e.number, 0), `+entryName+`, COALESCE(g.name, ''),
			COALESCE(e.hidden, e.rule_hidden, g.hidden, 0), `+entryLogo+`,
			CASE WHEN hc.channel_id IS NULL THEN COALESCE((SELECT name FROM channels WHERE id = e.rule_guide_id), '') ELSE '' END,
			COALESCE(e.rule_guide_shift, 0),
			COALESCE((SELECT COALESCE(m.name, m.rule_name, mc.name)
				FROM lineup_entry_rule_backups rb CROSS JOIN lineup_entries m ON m.id = rb.entry_id CROSS JOIN channels mc ON mc.id = m.channel_id
				WHERE rb.channel_id = e.channel_id AND m.lineup_id = e.lineup_id LIMIT 1), ''),
			(SELECT count(*) FROM lineup_entry_rule_backups WHERE entry_id = e.id),
			e.name IS NOT NULL, e.group_id IS NOT NULL, e.hidden IS NOT NULL, e.logo IS NOT NULL, hc.channel_id IS NOT NULL, e.pinned`+
		lineupEntryJoins+guideChoiceJoin+`
		WHERE e.lineup_id = ? AND s.enabled = 1 AND c.missing_since IS NULL AND `+takenEntry+`
		ORDER BY `+entryOrder, lineupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entryRow
	for rows.Next() {
		var e entryRow
		var shift int64
		if err := rows.Scan(&e.id, &e.source, &e.channel.Category, &e.channel.Name, &e.channel.Guide, &e.state.Number, &e.state.Name,
			&e.state.Group, &e.state.Hidden, &e.state.Logo, &e.state.Guide, &shift, &e.state.MergedInto, &e.state.Copies,
			&e.name, &e.group, &e.hidden, &e.logo, &e.guide, &e.number); err != nil {
			return nil, err
		}
		e.channel.Source = e.source
		e.state.Shift = time.Duration(shift) * time.Second
		out = append(out, e)
	}
	return out, rows.Err()
}

// PreviewLineupRule returns what a lineup would be with a rule in place of
// one of its own, or, with ruleID 0, after them. It saves nothing. A rule
// without an action changes nothing: its preview is what it matches. It
// returns the errors of AddLineupRule and SetLineupRule.
func (s *Store) PreviewLineupRule(ctx context.Context, lineupID, ruleID int64, r rules.Rule) (RulePreview, error) {
	var spec string
	var err error
	if r.Action != "" {
		if spec, err = checkRule(r); err != nil {
			return RulePreview{}, err
		}
	}
	if r.Match, err = rules.CheckMatch(r.Match); err != nil {
		return RulePreview{}, err
	}
	match, err := rules.Compile(r.Match)
	if err != nil {
		return RulePreview{}, err
	}
	var out RulePreview
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if err := ruleSource(ctx, tx, r); err != nil {
			return err
		}
		before, err := entryRows(ctx, tx, lineupID)
		if err != nil {
			return err
		}
		after := before
		if spec != "" {
			if ruleID == 0 {
				_, err = insertRule(ctx, tx, lineupID, spec)
			} else {
				err = replaceRule(ctx, tx, lineupID, ruleID, spec)
			}
			if err != nil {
				return err
			}
			if after, err = entryRows(ctx, tx, lineupID); err != nil {
				return err
			}
		}
		out = compareEntries(before, after, func(e entryRow) (matched, byHand bool) {
			return match.Matches(e.channel), e.byHand(r.Action)
		})
		return errPreviewed
	})
	if errors.Is(err, errPreviewed) {
		return out, nil
	}
	return RulePreview{}, ruleStoreError(err, "preview a rule of lineup", lineupID)
}

// compareEntries lists what differs between a lineup before and after a
// change; about says whether the change was meant for an entry, and whether
// the administrator's own edit stands in its way.
func compareEntries(before, after []entryRow, about func(entryRow) (matched, byHand bool)) RulePreview {
	var out RulePreview
	was := make(map[int64]EntryState, len(before))
	for _, e := range before {
		was[e.id] = e.state
	}
	for _, e := range after {
		c := RuleChange{EntryID: e.id, SourceID: e.source, ChannelName: e.channel.Name, Before: was[e.id], After: e.state}
		c.Matched, c.ByHand = about(e)
		switch {
		case c.Matched:
			out.Matches++
			if c.Changes() {
				out.Changed++
			}
		case c.Changes():
			out.Others++
		default:
			continue
		}
		out.Changes = append(out.Changes, c)
	}
	rank := func(c RuleChange) int {
		switch {
		case !c.Matched:
			return 2
		case !c.Changes():
			return 1
		}
		return 0
	}
	slices.SortStableFunc(out.Changes, func(a, b RuleChange) int { return cmp.Compare(rank(a), rank(b)) })
	return out
}
