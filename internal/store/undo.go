// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	sqlite3 "github.com/ncruces/go-sqlite3"
)

// Taking a change back (D197). A change to many channels, categories,
// shelves or titles at once is not undone by a second change that does the
// opposite: what each was before differs. So what the administrator set is
// read before the change and after it, and what differs is what the change
// did, whatever it was. Taking it back gives each value that the change set
// what it was before, if it is still what the change made it, and leaves
// alone what somebody set since.

// UndoScope is what a change can reach: a lineup with all that the
// administrator set of it, a kind's shelves, or some titles.
type UndoScope struct {
	Lineup  int64
	Shelves string // KindMovie or KindSeries
	Titles  []int64
}

// undoTable is a table that holds what the administrator set, and which of
// its rows a scope has.
type undoTable struct {
	name  string
	keys  []string
	cols  []string
	where string // what picks the scope's rows, with the scope's argument as ?1
	// own are the columns that Overscan sets by itself too: that one of
	// them changed since says nothing of what somebody did.
	own []string
	// set is for a table whose rows a change never makes or removes: only
	// their values change. The rows that where leaves out have the values
	// none, a JSON array, if it is not "".
	set  bool
	none string
	// again is for a table that gives an ID again once its row is gone: a
	// row that is there now with the ID of one that the change removed is
	// another, unless it has the same first value.
	again bool
	// swap is for a table whose rows can clash with each other while they
	// are put back one by one: they are removed first.
	swap bool
}

const (
	ofLineupEntries  = "entry_id IN (SELECT id FROM lineup_entries WHERE lineup_id = ?1)"
	ofLineupChannels = "channel_id IN (SELECT channel_id FROM lineup_entries WHERE lineup_id = ?1)"
)

// The tables of a lineup, in the order of undoLineupTables.
const (
	undoGroups = iota
	undoCategories
	undoRules
	undoEntries
	undoHeld
	undoSources
)

var undoLineupTables = []undoTable{
	undoGroups: {name: "lineup_groups", keys: []string{"id", "lineup_id"}, where: "lineup_id = ?1",
		cols: []string{"name", "hidden", "edited", "locked", "numbers_from", "transcode", "names", "failover"}, own: []string{"edited"}, again: true},
	undoCategories: {name: "lineup_categories", keys: []string{"lineup_id", "source_id", "category"}, cols: []string{"group_id"}, where: "lineup_id = ?1"},
	undoRules:      {name: "lineup_rules", keys: []string{"id", "lineup_id"}, cols: []string{"spec", "position"}, where: "lineup_id = ?1", own: []string{"position"}, again: true},
	undoEntries: {name: "lineup_entries", keys: []string{"id"}, set: true, where: "lineup_id = ?1",
		cols: []string{"name", "logo", "hidden", "locked", "group_id", "numbered_in", "number", "pinned", "rule_pinned"},
		own:  []string{"numbered_in", "number", "rule_pinned"}},
	undoHeld:    {name: "channel_health", keys: []string{"channel_id"}, cols: []string{"held"}, set: true, none: "[0]", where: "held = 1 AND " + ofLineupChannels},
	undoSources: {name: "sources", keys: []string{"id"}, cols: []string{"short_name"}, set: true, where: "?1 = ?1"},
	{name: "lineups", keys: []string{"id"}, cols: []string{"names", "failover"}, set: true, where: "id = ?1"},
	{name: "channels", keys: []string{"id"}, cols: []string{"repair", "transcode"}, set: true, none: "[null,null]",
		where: "(repair IS NOT NULL OR transcode IS NOT NULL) AND id IN (SELECT channel_id FROM lineup_entries WHERE lineup_id = ?1)"},
	{name: "lineup_entry_backups", keys: []string{"entry_id", "position"}, cols: []string{"channel_id"}, where: ofLineupEntries, swap: true},
	{name: "channel_guide_choices", keys: []string{"channel_id"}, cols: []string{"use_channel", "guide_channel_id", "chosen_at"}, where: ofLineupChannels},
}

var undoShelfTables = []undoTable{{name: "shelf_settings", keys: []string{"kind", "shelf"},
	cols: []string{"hidden", "name", "position", "locked", "transcode"}, where: "kind = ?1"}}

var undoTitleTables = []undoTable{{name: "titles", keys: []string{"id"}, cols: []string{"hidden", "locked"}, set: true,
	where: "id IN (SELECT value FROM json_each(?1))"}}

// tables returns a scope's tables, and the argument that picks its rows.
func (sc UndoScope) tables() ([]undoTable, any, error) {
	switch {
	case sc.Lineup != 0:
		return undoLineupTables, sc.Lineup, nil
	case sc.Shelves != "":
		return undoShelfTables, sc.Shelves, nil
	}
	ids, err := json.Marshal(sc.Titles)
	return undoTitleTables, string(ids), err
}

// undoRows are the rows of a scope's tables: for each table, the values of
// each row by its keys, both as JSON arrays.
type undoRows []map[string]string

func readUndoRows(ctx context.Context, tx *sql.Tx, tables []undoTable, arg any) (undoRows, error) {
	out := make(undoRows, len(tables))
	for i, t := range tables {
		out[i] = map[string]string{}
		q := "SELECT json_array(" + strings.Join(t.keys, ", ") + "), json_array(" + strings.Join(t.cols, ", ") + ") FROM " + t.name + " WHERE " + t.where
		if err := eachRow(ctx, tx, q, []any{arg}, func(rows *sql.Rows) error {
			var key, values string
			err := rows.Scan(&key, &values)
			out[i][key] = values
			return err
		}); err != nil {
			return nil, fmt.Errorf("%s: %w", t.name, err)
		}
	}
	return out, nil
}

// Snapshot is what the administrator had set at a moment.
type Snapshot struct {
	scope UndoScope
	rows  undoRows
}

// Snapshot reads what the administrator set of what the scope holds.
func (s *Store) Snapshot(ctx context.Context, scope UndoScope) (*Snapshot, error) {
	out := &Snapshot{scope: scope}
	tables, arg, err := scope.tables()
	if err == nil {
		err = s.inTx(ctx, func(tx *sql.Tx) (err error) {
			out.rows, err = readUndoRows(ctx, tx, tables, arg)
			return err
		})
	}
	if err != nil {
		return nil, fmt.Errorf("store: read what is set: %w", err)
	}
	return out, nil
}

// Undo is what a change did, to take it back.
type Undo struct {
	scope   UndoScope
	changes [][]undoChange // by table
}

// undoChange is what a change did to a row: its values before and after, ""
// if it had none.
type undoChange struct{ key, before, after string }

// Since returns what changed since a snapshot, or nil if nothing did.
func (s *Store) Since(ctx context.Context, before *Snapshot) (*Undo, error) {
	after, err := s.Snapshot(ctx, before.scope)
	if err != nil {
		return nil, err
	}
	tables, _, err := before.scope.tables()
	if err != nil {
		return nil, err
	}
	out := &Undo{scope: before.scope, changes: make([][]undoChange, len(tables))}
	n := 0
	for i, t := range tables {
		was, is := before.rows[i], after.rows[i]
		add := func(c undoChange) {
			if t.set && c.before == "" {
				c.before = t.none
			}
			if t.set && c.after == "" {
				c.after = t.none
			}
			if t.set && (c.before == "" || c.after == "") {
				return // a refresh made it or removed it meanwhile
			}
			out.changes[i] = append(out.changes[i], c)
			n++
		}
		for key, values := range was {
			if is[key] != values {
				add(undoChange{key, values, is[key]})
			}
		}
		for key, values := range is {
			if _, ok := was[key]; !ok {
				add(undoChange{key, "", values})
			}
		}
		slices.SortFunc(out.changes[i], func(a, b undoChange) int { return strings.Compare(a.key, b.key) })
	}
	if n == 0 {
		return nil, nil
	}
	return out, nil
}

// TakeBack takes a change back. It returns how many channels, categories,
// rules or titles it left as they are, since somebody changed them after,
// or since what they had is gone.
func (s *Store) TakeBack(ctx context.Context, u *Undo) (int, error) {
	tables, arg, err := u.scope.tables()
	if err != nil {
		return 0, err
	}
	var kept int
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now, err := readUndoRows(ctx, tx, tables, arg)
		if err != nil {
			return err
		}
		b := undoer{ctx: ctx, tx: tx, lineup: u.scope.Lineup, groups: map[string]string{}}
		steps := make([][]undoStep, len(tables))
		for i, t := range tables {
			if steps[i], err = b.plan(t, u.changes[i], now[i]); err != nil {
				return err
			}
		}
		if u.scope.Lineup != 0 {
			err = b.lineupBack(tables, steps)
		} else {
			for i, t := range tables {
				if err = b.rowsBack(t, steps[i]); err != nil {
					break
				}
			}
		}
		kept = b.kept
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("store: take a change back: %w", err)
	}
	return kept, nil
}

// undoStep is what taking a change back does to a row: gives it values,
// after making it if it is not there, or removes it.
type undoStep struct {
	key, now string // now is "" if the row is not there
	want     string // "" to remove it
}

// undoer takes a change back in a transaction.
type undoer struct {
	ctx    context.Context
	tx     *sql.Tx
	lineup int64
	kept   int
	// groups are the IDs, as JSON has them, that groups have now that
	// could not have theirs back.
	groups map[string]string
}

// plan works out what to do to a table's rows.
func (b *undoer) plan(t undoTable, changes []undoChange, now map[string]string) ([]undoStep, error) {
	var out []undoStep
	for _, c := range changes {
		is, there := now[c.key]
		if !there {
			is = t.none
		}
		switch {
		case t.set && is == "": // it is gone, with what was set of it
		case !t.set && c.before == "" && is == "", !t.set && c.after == "" && is == c.before: // it is so already
		case !t.set && (c.before == "" || c.after == ""):
			if t.again && c.after == "" && jsonAt(is, 0) != jsonAt(c.before, 0) {
				is = "" // another has its ID
			}
			if is != c.after {
				b.kept++
				continue
			}
			out = append(out, undoStep{c.key, is, c.before})
		case is == "":
			b.kept++ // it was removed since
		default:
			want, kept, err := mergeBack(t, c, is)
			if err != nil {
				return nil, err
			}
			if kept {
				b.kept++
			}
			if want != is {
				out = append(out, undoStep{c.key, is, want})
			}
		}
	}
	return out, nil
}

// mergeBack gives a row's values that a change set what they were before,
// unless something else changed them since; kept says that somebody did.
func mergeBack(t undoTable, c undoChange, now string) (want string, kept bool, err error) {
	before, err := valuesOf(c.before)
	if err != nil {
		return "", false, err
	}
	after, err := valuesOf(c.after)
	if err != nil {
		return "", false, err
	}
	is, err := valuesOf(now)
	if err != nil {
		return "", false, err
	}
	out := slices.Clone(is)
	for i := range is {
		same := func(x, y []json.RawMessage) bool { return string(x[i]) == string(y[i]) }
		switch {
		case same(before, after):
		case same(is, after):
			out[i] = before[i]
		case !same(is, before) && !slices.Contains(t.own, t.cols[i]):
			kept = true
		}
	}
	text, err := json.Marshal(out)
	return string(text), kept, err
}

// valuesOf returns the values of a JSON array, each as JSON.
func valuesOf(text string) ([]json.RawMessage, error) {
	var out []json.RawMessage
	err := json.Unmarshal([]byte(text), &out)
	return out, err
}

// exec runs a statement, and reports whether it changed anything: one that
// would break a rule of the database, such as a name used twice or a row
// that points to one that is gone, does not.
func (b *undoer) exec(query string, args ...any) (bool, error) {
	res, err := b.tx.ExecContext(b.ctx, query, args...)
	if errors.Is(err, sqlite3.CONSTRAINT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ofJSON is the value at place i of a JSON array that is argument n.
func ofJSON(n, i int) string { return fmt.Sprintf("json_extract(?%d, '$[%d]')", n, i) }

// isRow is the condition that picks the row with the keys of argument n.
func (t undoTable) isRow(n int) string {
	var out []string
	for i, key := range t.keys {
		out = append(out, key+" = "+ofJSON(n, i))
	}
	return strings.Join(out, " AND ")
}

// give gives a row the values at places from to to of its columns.
func (b *undoer) give(t undoTable, step undoStep, from, to int) (bool, error) {
	var set []string
	for i := from; i < to; i++ {
		set = append(set, t.cols[i]+" = "+ofJSON(1, i))
	}
	return b.exec("UPDATE "+t.name+" SET "+strings.Join(set, ", ")+" WHERE "+t.isRow(2), step.want, step.key)
}

// make makes a row with its keys and values.
func (b *undoer) make(t undoTable, step undoStep) (bool, error) {
	var values []string
	for i := range t.keys {
		values = append(values, ofJSON(1, i))
	}
	for i := range t.cols {
		values = append(values, ofJSON(2, i))
	}
	return b.exec("INSERT INTO "+t.name+" ("+strings.Join(t.keys, ", ")+", "+strings.Join(t.cols, ", ")+") VALUES ("+
		strings.Join(values, ", ")+")", step.key, step.want)
}

func (b *undoer) remove(t undoTable, step undoStep) (bool, error) {
	return b.exec("DELETE FROM "+t.name+" WHERE "+t.isRow(1), step.key)
}

// rowsBack puts back the rows of a table that need no more than that.
func (b *undoer) rowsBack(t undoTable, steps []undoStep) error {
	for _, step := range steps {
		if step.now != "" && (step.want == "" || t.swap) {
			if _, err := b.remove(t, step); err != nil {
				return err
			}
		}
	}
	for _, step := range steps {
		var ok bool
		var err error
		switch {
		case step.want == "":
			continue
		case step.now == "" || t.swap:
			ok, err = b.make(t, step)
		default:
			ok, err = b.give(t, step, 0, len(t.cols))
		}
		if err != nil {
			return err
		}
		if !ok {
			b.kept++
		}
	}
	return nil
}

// lineupBack puts a lineup back, then runs its rules, which do the rest.
func (b *undoer) lineupBack(tables []undoTable, steps [][]undoStep) error {
	if err := b.groupsBack(tables[undoGroups], steps[undoGroups]); err != nil {
		return err
	}
	if err := b.rulesBack(tables[undoRules], steps[undoRules]); err != nil {
		return err
	}
	for i := range steps[undoCategories] {
		step := &steps[undoCategories][i]
		var err error
		if step.want, err = b.mapGroups(step.want, 0); err != nil {
			return err
		}
	}
	if err := b.entriesBack(tables[undoEntries], steps[undoEntries]); err != nil {
		return err
	}
	for i, t := range tables {
		switch i {
		case undoGroups, undoRules, undoEntries:
			continue
		}
		if err := b.rowsBack(t, steps[i]); err != nil {
			return err
		}
	}
	if err := b.groupsGone(steps[undoGroups]); err != nil {
		return err
	}
	if len(steps[undoHeld]) > 0 || len(steps[undoSources]) > 0 {
		return applyEveryLineup(b.ctx, b.tx) // every lineup shows the same channels
	}
	return applyRules(b.ctx, b.tx, b.lineup)
}

// mapGroups gives a row the groups' IDs of now, at the places given of its
// values.
func (b *undoer) mapGroups(values string, places ...int) (string, error) {
	if values == "" || len(b.groups) == 0 {
		return values, nil
	}
	list, err := valuesOf(values)
	if err != nil {
		return "", err
	}
	for _, i := range places {
		if id, ok := b.groups[string(list[i])]; ok {
			list[i] = json.RawMessage(id)
		}
	}
	out, err := json.Marshal(list)
	return string(out), err
}

// jsonAt returns the value at place i of a JSON array, as JSON.
func jsonAt(values string, i int) string {
	list, err := valuesOf(values)
	if err != nil || i >= len(list) {
		return ""
	}
	return string(list[i])
}

// groupsBack makes the groups again that the change removed, and gives the
// others what they had. The groups that the change made stay for now, since
// channels may be in them, but give up their names.
func (b *undoer) groupsBack(t undoTable, steps []undoStep) error {
	for _, step := range steps {
		if step.now != "" && (step.want == "" || jsonAt(step.want, 0) != jsonAt(step.now, 0)) {
			if _, err := b.exec("UPDATE lineup_groups SET name = 'undo ' || id || ' ' || hex(randomblob(8)) WHERE "+t.isRow(1), step.key); err != nil {
				return err
			}
		}
	}
	for _, step := range steps {
		if step.want == "" {
			continue
		}
		if step.now != "" {
			ok, err := b.give(t, step, 0, len(t.cols))
			if err == nil && !ok {
				// Another group has its name now: it keeps the one it has.
				b.kept++
				if _, err = b.give(t, step, 1, len(t.cols)); err == nil {
					_, err = b.give(t, undoStep{key: step.key, want: step.now}, 0, 1)
				}
			}
			if err != nil {
				return err
			}
			continue
		}
		ok, err := b.make(t, step)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		// Another group has its ID now, or its name.
		var id int64
		err = b.tx.QueryRowContext(b.ctx, "SELECT id FROM lineup_groups WHERE lineup_id = ?1 AND name = "+ofJSON(2, 0), b.lineup, step.want).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			if err = b.tx.QueryRowContext(b.ctx, "INSERT INTO lineup_groups (lineup_id, name) VALUES (?1, "+ofJSON(2, 0)+") RETURNING id",
				b.lineup, step.want).Scan(&id); err == nil {
				_, err = b.give(t, undoStep{key: fmt.Sprintf("[%d,%d]", id, b.lineup), want: step.want}, 0, len(t.cols))
			}
		}
		if err != nil {
			return err
		}
		b.groups[jsonAt(step.key, 0)] = strconv.FormatInt(id, 10)
	}
	return nil
}

// groupsGone removes the groups that the change made, once what was in them
// is back where it was. One that something was put into since stays.
func (b *undoer) groupsGone(steps []undoStep) error {
	for _, step := range steps {
		if step.want != "" {
			continue
		}
		var id int64
		if err := json.Unmarshal([]byte(jsonAt(step.key, 0)), &id); err != nil {
			return err
		}
		// A group of its name is there again: what is in this one goes
		// there.
		var twin int64
		err := b.tx.QueryRowContext(b.ctx, "SELECT id FROM lineup_groups WHERE lineup_id = ?1 AND id <> ?2 AND name = "+ofJSON(3, 0),
			b.lineup, id, step.now).Scan(&twin)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			for _, q := range []string{"UPDATE lineup_categories SET group_id = ? WHERE group_id = ?", "UPDATE lineup_entries SET group_id = ? WHERE group_id = ?"} {
				if _, err := b.exec(q, twin, id); err != nil {
					return err
				}
			}
		}
		gone, err := b.exec(`DELETE FROM lineup_groups WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM lineup_categories WHERE group_id = ?1)
			AND NOT EXISTS (SELECT 1 FROM lineup_entries WHERE group_id = ?1)`, id)
		if err != nil {
			return err
		}
		if !gone {
			b.kept++
			if _, err := b.exec("UPDATE lineup_groups SET name = "+ofJSON(2, 0)+" WHERE id = ?1", id, step.now); err != nil {
				return err
			}
		}
	}
	return nil
}

// rulesBack puts a lineup's rules back, each in its place. Those added
// since go after them.
func (b *undoer) rulesBack(t undoTable, steps []undoStep) error {
	if len(steps) == 0 {
		return nil
	}
	// Out of the way first, further than orderRules moves them, so that no
	// place is held twice meanwhile.
	for _, step := range steps {
		var err error
		switch {
		case step.want == "":
			_, err = b.remove(t, step)
		case step.now != "":
			_, err = b.exec("UPDATE lineup_rules SET position = position + 6000000 WHERE "+t.isRow(1), step.key)
		}
		if err != nil {
			return err
		}
	}
	for _, step := range steps {
		if step.want == "" {
			continue
		}
		_, err := b.exec("UPDATE lineup_rules SET position = position + 3000000 WHERE lineup_id = ?1 AND position = "+ofJSON(2, 1), b.lineup, step.want)
		if err != nil {
			return err
		}
		if step.now != "" {
			_, err = b.give(t, step, 0, len(t.cols))
		} else if ok, bad := b.make(t, step); bad != nil {
			err = bad
		} else if !ok {
			// Another rule has its ID now.
			_, err = b.exec("INSERT INTO lineup_rules (lineup_id, spec, position) VALUES (?1, "+ofJSON(2, 0)+", "+ofJSON(2, 1)+")", b.lineup, step.want)
		}
		if err != nil {
			return err
		}
	}
	return orderRules(b.ctx, b.tx, b.lineup, 0, 0)
}

// entriesBack gives a lineup's entries what they had, their numbers last. A
// channel whose number another one took since gets a new one.
func (b *undoer) entriesBack(t undoTable, steps []undoStep) error {
	group, numbered := slices.Index(t.cols, "group_id"), slices.Index(t.cols, "numbered_in")
	number, pinned := slices.Index(t.cols, "number"), slices.Index(t.cols, "pinned")
	for i := range steps {
		step := &steps[i]
		var err error
		if step.want, err = b.mapGroups(step.want, group, numbered); err != nil {
			return err
		}
		if jsonAt(step.want, number) != jsonAt(step.now, number) {
			if _, err := b.exec("UPDATE lineup_entries SET number = NULL, pinned = 0 WHERE "+t.isRow(1), step.key); err != nil {
				return err
			}
		}
	}
	left := map[int64]bool{} // the sources of the channels without a number
	for _, step := range steps {
		ok, err := b.give(t, step, 0, number)
		if err == nil && !ok {
			// Its group is gone.
			b.kept++
			_, err = b.give(t, step, 0, group)
		}
		if err != nil {
			return err
		}
		if ok, err = b.give(t, step, number, len(t.cols)); err != nil {
			return err
		}
		if ok {
			continue
		}
		if jsonAt(step.want, pinned) == "1" {
			b.kept++
		}
		var source int64
		if err := b.tx.QueryRowContext(b.ctx, "SELECT c.source_id FROM lineup_entries e JOIN channels c ON c.id = e.channel_id WHERE e.id = "+ofJSON(1, 0),
			step.key).Scan(&source); err != nil {
			return err
		}
		left[source] = true
	}
	for source := range left {
		if err := numberChannels(b.ctx, b.tx, b.lineup, source, false); err != nil {
			return err
		}
	}
	return nil
}
