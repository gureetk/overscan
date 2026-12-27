// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/source"
)

// Names and failover for each group (D186, schema 67). A lineup's group can
// take texts out of its channels' names, put the short name of their
// source before them, and make the channels with the same name one, which
// plays from the next source when one does not start. A lineup's own
// settings hold for its groups that have none, and for its channels in no
// group. They run after the lineup's rules (D107), on the names and groups
// that those leave, and write what they do where the rules do; what the
// administrator set on a channel by hand (D47) wins over them.

// GroupSettings are what a group, or a lineup for its groups, says of its
// channels' names and failover. Nil says nothing: a group then follows its
// lineup, and a lineup that says nothing leaves its channels as they are.
type GroupSettings struct {
	Names    *rules.Names
	Failover *rules.Failover
}

// Over returns what holds for a group: its own settings, else its lineup's.
func (g GroupSettings) Over(lineup GroupSettings) GroupSettings {
	if g.Names == nil {
		g.Names = lineup.Names
	}
	if g.Failover == nil {
		g.Failover = lineup.Failover
	}
	return g
}

// ChangesNames reports whether the settings change any name.
func (g GroupSettings) ChangesNames() bool { return g.Names != nil && g.Names.Changes() }

// FailsOver reports whether the settings make copies one channel.
func (g GroupSettings) FailsOver() bool { return g.Failover != nil && g.Failover.On() }

func (g GroupSettings) values() (names, failover any, err error) {
	if g.Names != nil {
		text, err := json.Marshal(g.Names)
		if err != nil {
			return nil, nil, err
		}
		names = string(text)
	}
	if g.Failover != nil {
		text, err := json.Marshal(g.Failover)
		if err != nil {
			return nil, nil, err
		}
		failover = string(text)
	}
	return names, failover, nil
}

// readGroupSettings reads settings as the database keeps them.
func readGroupSettings(names, failover sql.NullString) (GroupSettings, error) {
	var g GroupSettings
	if names.Valid {
		g.Names = &rules.Names{}
		if err := json.Unmarshal([]byte(names.String), g.Names); err != nil {
			return g, fmt.Errorf("names: %w", err)
		}
	}
	if failover.Valid {
		g.Failover = &rules.Failover{}
		if err := json.Unmarshal([]byte(failover.String), g.Failover); err != nil {
			return g, fmt.Errorf("failover: %w", err)
		}
	}
	return g, nil
}

// lineupSettings reads a lineup's own settings, and those of its groups
// that have any, by their IDs.
func lineupSettings(ctx context.Context, tx *sql.Tx, lineupID int64) (GroupSettings, map[int64]GroupSettings, error) {
	var own GroupSettings
	var names, failover sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT names, failover FROM lineups WHERE id = ?", lineupID).Scan(&names, &failover)
	if errors.Is(err, sql.ErrNoRows) {
		return own, nil, ErrNotFound
	}
	if err == nil {
		own, err = readGroupSettings(names, failover)
	}
	if err != nil {
		return own, nil, err
	}
	groups := map[int64]GroupSettings{}
	err = eachRow(ctx, tx, `
		SELECT id, names, failover FROM lineup_groups
		WHERE lineup_id = ? AND (names IS NOT NULL OR failover IS NOT NULL)`, []any{lineupID}, func(rows *sql.Rows) error {
		var id int64
		if err := rows.Scan(&id, &names, &failover); err != nil {
			return err
		}
		g, err := readGroupSettings(names, failover)
		groups[id] = g
		return err
	})
	return own, groups, err
}

// ChangeGroupSettings changes the settings of a group of the lineup, or,
// with group 0, those that the lineup has for its groups, as change does,
// and runs the lineup's rules. It returns ErrNotFound for a group that is
// not the lineup's, and a *rules.Error for settings that cannot be.
func (s *Store) ChangeGroupSettings(ctx context.Context, lineupID, groupID int64, change func(*GroupSettings)) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		own, groups, err := lineupSettings(ctx, tx, lineupID)
		if err != nil {
			return err
		}
		set := own
		if groupID != 0 {
			if err := checkGroup(ctx, tx, lineupID, groupID); err != nil {
				return err
			}
			set = groups[groupID]
		}
		change(&set)
		if set, err = checkGroupSettings(ctx, tx, set); err != nil {
			return err
		}
		if err := saveGroupSettings(ctx, tx, lineupID, groupID, set); err != nil {
			return err
		}
		if groupID != 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE lineup_groups SET edited = 1 WHERE id = ?", groupID); err != nil {
				return err
			}
		}
		return applyRules(ctx, tx, lineupID)
	})
	var bad *rules.Error
	if err == nil || errors.Is(err, ErrNotFound) || errors.As(err, &bad) {
		return err
	}
	return fmt.Errorf("store: settings of group %d of lineup %d: %w", groupID, lineupID, err)
}

// checkGroupSettings returns settings as internal/rules tidies them, or
// the first mistake in them.
func checkGroupSettings(ctx context.Context, tx *sql.Tx, set GroupSettings) (GroupSettings, error) {
	if set.Names != nil {
		n, err := rules.CheckNames(*set.Names)
		if err != nil {
			return set, err
		}
		set.Names = &n
	}
	if set.Failover != nil {
		f, err := rules.CheckFailover(*set.Failover)
		if err != nil {
			return set, err
		}
		if err := ruleSource(ctx, tx, f.Rule()); err != nil {
			return set, err
		}
		set.Failover = &f
	}
	return set, nil
}

func saveGroupSettings(ctx context.Context, tx *sql.Tx, lineupID, groupID int64, set GroupSettings) error {
	names, failover, err := set.values()
	if err != nil {
		return err
	}
	if groupID == 0 {
		_, err = tx.ExecContext(ctx, "UPDATE lineups SET names = ?, failover = ? WHERE id = ?", names, failover, lineupID)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE lineup_groups SET names = ?, failover = ? WHERE id = ?", names, failover, groupID)
	}
	return err
}

// dropSourceOrder takes a source that is gone out of the order of sources
// of a lineup's settings and its groups'.
func dropSourceOrder(ctx context.Context, tx *sql.Tx, lineupID, sourceID int64) error {
	own, groups, err := lineupSettings(ctx, tx, lineupID)
	if err != nil {
		return err
	}
	groups[0] = own
	for id, set := range groups {
		if set.Failover == nil || !slices.Contains(set.Failover.Sources, sourceID) {
			continue
		}
		set.Failover.Sources = slices.DeleteFunc(set.Failover.Sources, func(id int64) bool { return id == sourceID })
		if err := saveGroupSettings(ctx, tx, lineupID, id, set); err != nil {
			return err
		}
	}
	return nil
}

// SetSourceShortName gives a source the short name that groups put before
// its channels' names, or none, with "", so that its name does.
func (s *Store) SetSourceShortName(ctx context.Context, sourceID int64, short string) error {
	short, err := rules.CheckShortName(short)
	if err != nil {
		return err
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var had string
		err := tx.QueryRowContext(ctx, "SELECT short_name FROM sources WHERE id = ? AND type <> '"+source.TypeOwn+"'", sourceID).Scan(&had)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || had == short {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE sources SET short_name = ? WHERE id = ?", short, sourceID); err != nil {
			return err
		}
		return applyEveryLineup(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("store: short name of source %d: %w", sourceID, err)
	}
	return nil
}

// shortNames returns what stands for each source before its channels'
// names: its short name, else its name. The household's own channels, whose
// source no one named, have none.
func shortNames(ctx context.Context, tx *sql.Tx) (map[int64]string, error) {
	out := map[int64]string{}
	err := eachRow(ctx, tx, "SELECT id, name, short_name FROM sources WHERE type <> '"+source.TypeOwn+"'", nil, func(rows *sql.Rows) error {
		var id int64
		var name, short string
		err := rows.Scan(&id, &name, &short)
		out[id] = cmp.Or(short, name)
		return err
	})
	return out, err
}

// ruleEffect is what a lineup's rules and its groups' settings do to an
// entry.
type ruleEffect struct {
	hidden sql.NullInt64
	name   sql.NullString
	group  string // the name of the group a rule moves it to, "" if none
	logo   sql.NullString
	guide  sql.NullInt64
	shift  sql.NullInt64

	// called is what the channel is called without its source's short name,
	// for finding the others with that name.
	called string

	backups []int64 // the channels that merges make its backups
	// For a copy that a merge rule hid: the entry that it is a backup of,
	// as an index, and what the rules before said of it.
	merged     bool
	mergedInto int
	before     sql.NullInt64
}

// runGroupSettings works out what the settings of a lineup's groups do to
// its entries, after its rules did what effects says. ruleGroups holds the
// IDs of the groups that rules move entries to, by name.
func runGroupSettings(ctx context.Context, tx *sql.Tx, lineupID int64, own GroupSettings, groups map[int64]GroupSettings,
	entries []ruleEntry, effects []ruleEffect, ruleGroups map[string]int64) error {
	seen, err := loadGroupVisibility(ctx, tx, lineupID)
	if err != nil {
		return err
	}
	short, err := shortNames(ctx, tx)
	if err != nil {
		return err
	}
	members := map[int64][]int{} // by group, as indexes into entries
	for i, e := range entries {
		// A channel that no group of a lineup of its own groups takes is
		// not the lineup's.
		if id := entryGroup(e, effects[i], ruleGroups, seen); id != 0 || !e.missing {
			members[id] = append(members[id], i)
		}
	}
	for id, list := range members {
		set := groups[id].Over(own)
		takeOut := func(name string) string { return name }
		if set.Names != nil {
			if takeOut, err = rules.CompileNames(*set.Names); err != nil {
				return fmt.Errorf("names of group %d: %w", id, err)
			}
		}
		for _, i := range list {
			e, ef := entries[i], &effects[i]
			name := e.ch.Name
			if ef.name.Valid {
				name = ef.name.String
			}
			name = takeOut(name)
			ef.called = cmp.Or(e.handName, name)
			if set.Names != nil && set.Names.Prefix {
				name = rules.Prefixed(short[e.source], name)
			}
			ef.name = sql.NullString{String: name, Valid: name != e.ch.Name}
			if !ef.name.Valid {
				ef.name.String = ""
			}
		}
		if !set.FailsOver() {
			continue
		}
		merger, err := rules.CompileMerge(set.Failover.Rule())
		if err != nil {
			return fmt.Errorf("failover of group %d: %w", id, err)
		}
		key := func(i int) string {
			// Folded, so that a raised "HD" is one, and accents do not
			// keep two sources' names apart.
			return merger.Key(rules.Channel{Name: Fold(effects[i].called), Guide: entries[i].ch.Guide})
		}
		for _, g := range copiesOf(entries, list, key) {
			// A copy that a merge rule hid behind another of these is one
			// among them again: this group's order says which shows.
			hidden := func(i int) sql.NullInt64 {
				if ef := effects[i]; ef.merged && slices.Contains(g, ef.mergedInto) {
					return ef.before
				}
				return effects[i].hidden
			}
			orderCopies(g, entries, set.Failover.Rule(), merger, func(i int) bool {
				return seen.showsIn(id, entries[i], hidden(i))
			})
			first := &effects[g[0]]
			if first.merged && slices.Contains(g, first.mergedInto) {
				first.hidden, first.merged = first.before, false
			}
			// The group's copies, in its order, then what merge rules gave
			// any of them besides.
			var backups []int64
			for _, i := range g[1:] {
				backups = append(backups, entries[i].channel)
			}
			for _, i := range g {
				for _, channel := range effects[i].backups {
					if channel != entries[g[0]].channel && !slices.Contains(backups, channel) {
						backups = append(backups, channel)
					}
				}
			}
			for _, i := range g[1:] {
				effects[i].merge(g[0])
			}
			first.backups = backups[:min(len(backups), MaxBackups)]
		}
	}
	return nil
}

// entryGroup returns the group that an entry is in: the one that the
// administrator moved it to, else a rule's, else its category's; 0 if none.
func entryGroup(e ruleEntry, ef ruleEffect, ruleGroups map[string]int64, seen *groupVisibility) int64 {
	switch {
	case e.handGroup.Valid:
		return e.handGroup.Int64
	case ef.group != "":
		return ruleGroups[ef.group]
	}
	return seen.categories[categoryKey{e.source, e.ch.Category}]
}

// merge hides a copy, as a backup of the entry with index into.
func (ef *ruleEffect) merge(into int) {
	if !ef.merged {
		ef.before = ef.hidden
	}
	ef.merged, ef.mergedInto, ef.backups = true, into, nil
	ef.hidden = sql.NullInt64{Int64: 1, Valid: true}
}

// orderCopies puts the copies of a channel in the order in which they
// play, the one that shows first: those that devices see, as shows says,
// then those of the sources that the rule puts first, then those of the
// quality that it prefers, then the lineup's order.
func orderCopies(copies []int, entries []ruleEntry, r rules.Rule, merger rules.Merger, shows func(i int) bool) {
	place := map[int64]int{}
	for i, id := range r.Sources {
		place[id] = i + 1
	}
	// A source that the rule does not name comes after those it does.
	placeOf := func(i int) int {
		if p, ok := place[entries[i].source]; ok {
			return p
		}
		return len(r.Sources) + 1
	}
	unseen := func(i int) int {
		if shows(i) && !entries[i].held {
			return 0
		}
		return 1
	}
	preferred := func(i int) int {
		switch {
		case r.Prefer == rules.Best:
			return -entries[i].rank
		case merger.Prefers(entries[i].ch):
			return 0
		}
		return 1
	}
	slices.SortStableFunc(copies, func(a, b int) int {
		x, y := entries[a], entries[b]
		return cmp.Or(cmp.Compare(unseen(a), unseen(b)), cmp.Compare(placeOf(a), placeOf(b)),
			cmp.Compare(preferred(a), preferred(b)), compareNumbers(x.number, y.number),
			cmp.Compare(x.source, y.source), cmp.Compare(x.position, y.position))
	})
}

// Preview is what a group, or a whole lineup, would show with settings that
// nobody has saved.
type Preview struct {
	Channels []PreviewChannel // in the lineup's order, without the copies that would be others' backups
	Copies   int              // how many copies that leaves out
	// Starts are what many of the names would still start with, such as
	// "UK |", for the texts to take out.
	Starts []rules.Start
}

// PreviewChannel is a channel of a preview.
type PreviewChannel struct {
	EntryID     int64
	GroupID     int64  // 0 for none
	Name        string // as devices would see it
	ChannelName string // as its source names it
	SourceID    int64
	Hidden      bool            // devices would not see it
	Backups     []PreviewBackup // from its group's failover and merge rules, in order
}

// PreviewBackup is a channel that would be another's backup.
type PreviewBackup struct {
	ChannelID   int64
	SourceID    int64
	ChannelName string // as its source names it
}

// maxStarts caps a preview's Starts.
const maxStarts = 5

// PreviewGroupSettings returns what a group of the lineup, or with group 0
// the whole lineup, would show with the given settings in place of its own
// and with the short names given for sources in place of theirs. It saves
// nothing. It returns ErrNotFound for a group that is not the lineup's,
// and a *rules.Error for settings that cannot be.
func (s *Store) PreviewGroupSettings(ctx context.Context, lineupID, groupID int64, set GroupSettings, short map[int64]string) (Preview, error) {
	var out Preview
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if groupID != 0 {
			if err := checkGroup(ctx, tx, lineupID, groupID); err != nil {
				return err
			}
		}
		set, err := checkGroupSettings(ctx, tx, set)
		if err != nil {
			return err
		}
		own, groups, err := lineupSettings(ctx, tx, lineupID)
		if err != nil {
			return err
		}
		if groupID == 0 {
			own = set
		} else {
			groups[groupID] = set
		}
		for id, name := range short {
			if name, err = rules.CheckShortName(name); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE sources SET short_name = ? WHERE id = ?", name, id); err != nil {
				return err
			}
		}
		list, err := lineupRules(ctx, tx, lineupID)
		if err != nil {
			return err
		}
		entries, err := ruleEntries(ctx, tx, lineupID)
		if err != nil {
			return err
		}
		effects, _, ruleGroups, err := workOutRules(ctx, tx, lineupID, list, entries)
		if err != nil {
			return err
		}
		if err := runGroupSettings(ctx, tx, lineupID, own, groups, entries, effects, ruleGroups); err != nil {
			return err
		}
		seen, err := loadGroupVisibility(ctx, tx, lineupID)
		if err != nil {
			return err
		}
		out = preview(groupID, entries, effects, ruleGroups, seen)
		// Nothing is kept, not even a group that a rule made meanwhile.
		return errPreviewed
	})
	var bad *rules.Error
	switch {
	case errors.Is(err, errPreviewed):
		return out, nil
	case errors.Is(err, ErrNotFound) || errors.As(err, &bad):
		return Preview{}, err
	}
	return Preview{}, fmt.Errorf("store: preview group %d of lineup %d: %w", groupID, lineupID, err)
}

// errPreviewed ends a preview's transaction without saving it.
var errPreviewed = errors.New("store: only a preview")

// preview is what the entries of a group, or with group 0 all of them, look
// like after what effects says.
func preview(groupID int64, entries []ruleEntry, effects []ruleEffect, ruleGroups map[string]int64, seen *groupVisibility) Preview {
	var out Preview
	byChannel := make(map[int64]int, len(entries))
	var shown []int
	var names []string
	for i, e := range entries {
		byChannel[e.channel] = i
		if e.missing || !e.enabled || groupID != 0 && entryGroup(e, effects[i], ruleGroups, seen) != groupID {
			continue
		}
		names = append(names, effects[i].called)
		if effects[i].merged {
			out.Copies++
			continue
		}
		shown = append(shown, i)
	}
	out.Starts = rules.Starts(names, maxStarts)
	slices.SortFunc(shown, func(a, b int) int {
		x, y := entries[a], entries[b]
		return cmp.Or(compareNumbers(x.number, y.number), cmp.Compare(x.source, y.source), cmp.Compare(x.position, y.position))
	})
	for _, i := range shown {
		e, ef := entries[i], effects[i]
		group := entryGroup(e, ef, ruleGroups, seen)
		c := PreviewChannel{EntryID: e.id, GroupID: group, Name: cmp.Or(e.handName, ef.name.String, e.ch.Name), ChannelName: e.ch.Name,
			SourceID: e.source, Hidden: e.held || !seen.showsIn(group, e, ef.hidden)}
		for _, channel := range ef.backups {
			if j, ok := byChannel[channel]; ok {
				c.Backups = append(c.Backups, PreviewBackup{channel, entries[j].source, entries[j].ch.Name})
			}
		}
		out.Channels = append(out.Channels, c)
	}
	return out
}
