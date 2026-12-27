// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// The lists of a lineup's entries that the admin shows beside its groups
// (D188): what devices see, what does not start, lacks a guide or a logo,
// and what is hidden.

// EntryList names some of a lineup's entries.
type EntryList string

// The lists. An entry that devices see can be on several of the first four;
// one that they do not see is on one of the last two, or, if it only waits
// to play again, on EntriesFailing.
const (
	EntriesShown   EntryList = "shown"    // what devices see
	EntriesFailing EntryList = "failing"  // their streams failed to start the last time, or they wait to play again
	EntriesNoGuide EntryList = "no_guide" // nothing gives them programmes; radio stations are left out
	EntriesNoLogo  EntryList = "no_logo"  // no logo is found for them (D185)
	EntriesHidden  EntryList = "hidden"   // devices do not see them, for any reason but the next one
	EntriesCopies  EntryList = "copies"   // hidden as copies of another channel, which plays them (D113, D186)
)

// The conditions of the lists, for an entry as lineupEntryJoins and
// guideMatchJoin join it.
const (
	failingEntry = `(COALESCE(hh.failures, 0) > 0 OR COALESCE(hh.held, 0) = 1)`
	noGuideEntry = `(c.radio = 0 AND NOT ` + noGuideSQL + ` AND hc.guide_channel_id IS NULL AND gm.channel_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM programmes p JOIN source_guides sg ON sg.source_id = p.source_id AND sg.generation = p.generation
				WHERE p.channel_id = ` + guideChannelSQL + `))`
	noLogoEntry = `(e.logo IS NULL AND (` + entryLogo + ` = '' OR e.rule_logo IS NULL AND ` + sharedLogoSQL + ` AND ` + entryLogo + ` = c.logo))`
	copyEntry   = `(e.hidden IS NULL AND COALESCE(e.rule_hidden, 0) = 1 AND c.missing_since IS NULL
			AND (e.lineup_id, e.channel_id) IN (SELECT m.lineup_id, rb.channel_id
				FROM lineup_entry_rule_backups rb JOIN lineup_entries m ON m.id = rb.entry_id))`
)

// entryList returns the tables that a query of a list's entries reads, and
// its condition.
func entryList(list EntryList) (from, cond string, err error) {
	from = lineupEntryJoins
	switch list {
	case "":
		return from, "1", nil
	case EntriesShown:
		return from, "(" + shownEntry + ")", nil
	case EntriesFailing:
		return from, "(" + seenEntry + " AND " + failingEntry + ")", nil
	case EntriesNoGuide:
		return from + guideMatchJoin, "(" + shownEntry + " AND " + noGuideEntry + ")", nil
	case EntriesNoLogo:
		return from, "(" + shownEntry + " AND " + noLogoEntry + ")", nil
	case EntriesHidden:
		return from, "(NOT (" + seenEntry + ") AND NOT " + copyEntry + ")", nil
	case EntriesCopies:
		return from, "(NOT (" + seenEntry + ") AND " + copyEntry + ")", nil
	}
	return "", "", fmt.Errorf("no such list of entries %q", list)
}

// EntryCounts counts the entries on each list.
type EntryCounts struct {
	Shown, Failing, NoGuide, NoLogo, Hidden, Copies int
	Held                                            int // of those failing, the ones hidden until they play again
}

// CountEntries counts the entries of a lineup, or, if group is not nil, of a
// group of it (0 for those in none), on each list.
func (s *Store) CountEntries(ctx context.Context, lineupID int64, group *int64) (EntryCounts, error) {
	where, args := " WHERE e.lineup_id = ? AND s.enabled = 1 AND "+takenEntry, []any{lineupID}
	if group != nil {
		where += " AND COALESCE(g.id, 0) = ?"
		args = append(args, *group)
	}
	var n EntryCounts
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(sum(seen AND NOT held), 0), COALESCE(sum(seen AND failing), 0),
			COALESCE(sum(no_guide), 0), COALESCE(sum(no_logo), 0),
			COALESCE(sum(NOT seen AND NOT copy), 0), COALESCE(sum(NOT seen AND copy), 0), COALESCE(sum(seen AND held), 0)
		FROM (SELECT seen, held, failing, no_logo, copy, CASE WHEN seen AND NOT held THEN lacks_guide ELSE 0 END AS no_guide
			FROM (SELECT (`+seenEntry+`) AS seen, COALESCE(hh.held, 0) AS held, `+failingEntry+` AS failing,
				`+noGuideEntry+` AS lacks_guide, CASE WHEN `+shownEntry+` THEN `+noLogoEntry+` ELSE 0 END AS no_logo,
				`+copyEntry+` AS copy`+lineupEntryJoins+guideMatchJoin+where+`))`, args...).
		Scan(&n.Shown, &n.Failing, &n.NoGuide, &n.NoLogo, &n.Hidden, &n.Copies, &n.Held)
	if err != nil {
		return n, fmt.Errorf("store: count the entries of lineup %d: %w", lineupID, err)
	}
	return n, nil
}

// EntryLacks says what an entry that devices see lacks.
type EntryLacks struct{ Guide, Logo bool }

// EntriesLacking returns, of the entries given of a lineup, those that
// devices see and that lack a guide or a logo.
func (s *Store) EntriesLacking(ctx context.Context, lineupID int64, entryIDs []int64) (map[int64]EntryLacks, error) {
	out := map[int64]EntryLacks{}
	if len(entryIDs) == 0 {
		return out, nil
	}
	args := []any{lineupID}
	for _, id := range entryIDs {
		args = append(args, id)
	}
	err := eachRow(ctx, s.db, "SELECT e.id, "+noGuideEntry+", "+noLogoEntry+lineupEntryJoins+guideMatchJoin+
		" WHERE e.lineup_id = ? AND e.id IN (?"+strings.Repeat(", ?", len(entryIDs)-1)+") AND "+shownEntry, args,
		func(rows *sql.Rows) error {
			var id int64
			var l EntryLacks
			if err := rows.Scan(&id, &l.Guide, &l.Logo); err != nil {
				return err
			}
			if l.Guide || l.Logo {
				out[id] = l
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store: what entries of lineup %d lack: %w", lineupID, err)
	}
	return out, nil
}

// isNumber reports whether text is made of digits alone.
func isNumber(text string) bool {
	return text != "" && strings.Trim(text, "0123456789") == ""
}
