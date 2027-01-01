// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"overscan.gureet.ca/internal/source"
)

// Reading categories of a Stalker portal ahead (D204, schema 74). A player
// that signs in with an account's login asks for whole lists, and a portal
// gives them 14 titles at a time, so the administrator picks the categories
// that players get, and the library reads their pages in the background.
// This keeps the picks, and how far it is with each category, so that it
// goes on after a restart where it was, and what it asks a day later is only
// what changed.

// aheadPicked is the condition, on a category c, that the administrator
// picked it for players.
const aheadPicked = `EXISTS (SELECT 1 FROM source_categories pick WHERE pick.source_id = c.source_id AND pick.kind = c.kind
	AND pick.source_key = c.source_key AND pick.ahead = 1)`

// PickAhead picks categories of a Stalker portal's films or series for
// players, by their keys, or leaves them out again, and returns how many it
// changed. A category that is picked is read from its start. Keys that the
// portal has no category for are left out. It returns ErrNotFound for a
// source that is no portal.
func (s *Store) PickAhead(ctx context.Context, sourceID int64, kind string, picks map[string]bool) (int, error) {
	fail := func(err error) (int, error) {
		return 0, fmt.Errorf("store: categories of portal %d for players: %w", sourceID, err)
	}
	if err := checkKind(kind); err != nil {
		return fail(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	var portal bool
	err = tx.QueryRowContext(ctx, "SELECT type = '"+source.TypeStalker+"' FROM sources WHERE id = ?", sourceID).Scan(&portal)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !portal {
		return 0, ErrNotFound
	}
	if err != nil {
		return fail(err)
	}
	changed := 0
	for key, on := range picks {
		res, err := tx.ExecContext(ctx, "UPDATE source_categories SET ahead = ? WHERE source_id = ? AND kind = ? AND source_key = ? AND ahead <> ?",
			on, sourceID, kind, key, on)
		if err != nil {
			return fail(err)
		}
		n, err := rowsAffected(res)
		if err != nil {
			return fail(err)
		}
		changed += n
		if n == 0 || !on {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE library_categories SET ahead_from = NULL, ahead_at = NULL, ahead_checked = NULL, ahead_total = NULL
			WHERE source_id = ? AND kind = ? AND source_key = ?`, sourceID, kind, key); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return changed, nil
}

// AheadSources returns the sources with categories to read in the
// background: the enabled Stalker portals with one picked for players.
func (s *Store) AheadSources(ctx context.Context) ([]int64, error) {
	var out []int64
	err := eachRow(ctx, s.db, `SELECT s.id FROM sources s
		WHERE s.enabled = 1 AND s.type = '`+source.TypeStalker+`'
			AND EXISTS (SELECT 1 FROM source_categories pick WHERE pick.source_id = s.id AND pick.ahead = 1)
		ORDER BY s.id`, nil, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		out = append(out, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: sources read ahead: %w", err)
	}
	return out, nil
}

// AheadCategory is a portal's category, and how far reading it ahead is.
type AheadCategory struct {
	PortalCategory
	// From is when the reading of the whole category that is under way
	// began; zero if none is. Pages read since then need not be read again.
	From time.Time
	// Begun says that its first page was read since From.
	Begun bool
	// At is when it was last read whole, and Checked when it was last
	// looked at for changes; zero if never.
	At, Checked time.Time
	// Expected is how many items it holds if nothing left it since it was
	// read whole: those of then, and the new ones read since.
	Expected int
}

// AheadCategories returns the categories of a portal's films and series
// that are read ahead, those of its films and of its series in turn, in the
// portal's order: the ones picked for players that the portal lists and that
// devices see.
func (s *Store) AheadCategories(ctx context.Context, sourceID int64) ([]AheadCategory, error) {
	var out []AheadCategory
	err := eachRow(ctx, s.db, `
		SELECT c.id, c.source_id, c.kind, c.source_key, c.name, COALESCE(c.total, -1), c.ahead_from, c.ahead_at, c.ahead_checked,
			COALESCE(c.ahead_total, 0),
			EXISTS (SELECT 1 FROM portal_pages p WHERE p.category_id = c.id AND p.page = 1 AND p.read_at >= c.ahead_from)
		FROM library_categories c JOIN sources s ON s.id = c.source_id
		WHERE c.source_id = ? AND `+portalCategoryShown+` AND `+aheadPicked+`
		ORDER BY c.position, c.kind, c.id`, []any{sourceID}, func(rows *sql.Rows) error {
		var c AheadCategory
		var from, at, checked sql.NullString
		if err := rows.Scan(&c.ID, &c.SourceID, &c.Kind, &c.Key, &c.Name, &c.Total, &from, &at, &checked, &c.Expected, &c.Begun); err != nil {
			return err
		}
		for _, t := range []struct {
			text sql.NullString
			to   *time.Time
		}{{from, &c.From}, {at, &c.At}, {checked, &c.Checked}} {
			if t.text.Valid {
				v, err := parseTime(t.text.String)
				if err != nil {
					return err
				}
				*t.to = v
			}
		}
		out = append(out, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: categories of portal %d to read ahead: %w", sourceID, err)
	}
	return out, nil
}

// BeginAhead begins the reading of a whole category: the pages read since
// from count as read for it.
func (s *Store) BeginAhead(ctx context.Context, categoryID int64, from time.Time) error {
	if _, err := s.db.ExecContext(ctx, "UPDATE library_categories SET ahead_from = ? WHERE id = ?", formatTime(from), categoryID); err != nil {
		return fmt.Errorf("store: portal shelf %d ahead: %w", categoryID, err)
	}
	return nil
}

// NextAheadPage returns the first page of a category, from 1, that was not
// read since from.
func (s *Store) NextAheadPage(ctx context.Context, categoryID int64, from time.Time) (int, error) {
	next := 1
	err := eachRow(ctx, s.db, "SELECT page FROM portal_pages WHERE category_id = ? AND read_at >= ? ORDER BY page",
		[]any{categoryID, formatTime(from)}, func(rows *sql.Rows) error {
			var p int
			err := rows.Scan(&p)
			if p == next {
				next++
			}
			return err
		})
	if err != nil {
		return 0, fmt.Errorf("store: pages of portal shelf %d: %w", categoryID, err)
	}
	return next, nil
}

// FinishAhead records that a category was read whole by the given time.
// The titles of it that no page lists any more are marked missing, and come
// back with their IDs and progress if a page lists them within
// LibraryGrace. It returns how many they are.
func (s *Store) FinishAhead(ctx context.Context, categoryID int64, at time.Time) (missing int, err error) {
	fail := func(err error) (int, error) {
		return 0, fmt.Errorf("store: portal shelf %d read ahead: %w", categoryID, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	when := formatTime(at)
	// A title that is no longer in the category can still be on another
	// shelf.
	if _, err := tx.ExecContext(ctx, `DELETE FROM portal_titles WHERE category_id = ?1
		AND seen_at < (SELECT ahead_from FROM library_categories WHERE id = ?1)`, categoryID); err != nil {
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_categories SET ahead_from = NULL, ahead_at = ?1, ahead_checked = ?1,
		ahead_total = COALESCE(total, 0) WHERE id = ?2`, when, categoryID); err != nil {
		return fail(err)
	}
	// A title past the end of a category that became shorter was read
	// before that, on a page that is no more.
	if _, err := tx.ExecContext(ctx, `UPDATE titles SET position = 0 WHERE category_id = ?1
		AND position > (SELECT COALESCE(total, 0) FROM library_categories WHERE id = ?1)`, categoryID); err != nil {
		return fail(err)
	}
	if err := rehome(ctx, tx, "category_id = ? AND position = 0", categoryID); err != nil {
		return fail(err)
	}
	res, err := tx.ExecContext(ctx, "UPDATE titles SET missing_since = ? WHERE category_id = ? AND position = 0 AND missing_since IS NULL",
		when, categoryID)
	if err != nil {
		return fail(err)
	}
	if missing, err = rowsAffected(res); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return missing, nil
}

// rehome gives the titles that a condition picks to another category that
// lists them, one of those picked for players, which are read whole again
// now and then, so what they list is so. The title has no place there until
// the page that lists it is read again.
func rehome(ctx context.Context, tx *sql.Tx, which string, args ...any) error {
	const other = `FROM portal_titles p JOIN library_categories c ON c.id = p.category_id JOIN sources s ON s.id = c.source_id
		WHERE p.title_id = titles.id AND c.id <> titles.category_id AND ` + portalCategoryShown + ` AND ` + aheadPicked
	_, err := tx.ExecContext(ctx, `UPDATE titles SET position = 0, category_id = (SELECT min(c.id) `+other+`)
		WHERE `+which+` AND EXISTS (SELECT 1 `+other+`)`, args...)
	return err
}

// SetAheadChecked records that a category was looked at for changes.
func (s *Store) SetAheadChecked(ctx context.Context, categoryID int64, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, "UPDATE library_categories SET ahead_checked = ? WHERE id = ?", formatTime(at), categoryID); err != nil {
		return fmt.Errorf("store: portal shelf %d ahead: %w", categoryID, err)
	}
	return nil
}

// TidyPortal ends a round of reading a portal ahead: the titles in
// categories that the portal no longer lists, or that the household does
// not take (D135), are marked missing, and the titles missing for longer
// than LibraryGrace are removed.
func (s *Store) TidyPortal(ctx context.Context, sourceID int64, at time.Time) error {
	fail := func(err error) error { return fmt.Errorf("store: portal %d ahead: %w", sourceID, err) }
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	const unlisted = `c.source_id = ?1 AND EXISTS (SELECT 1 FROM library_reads r
		WHERE r.source_id = c.source_id AND r.kind = c.kind AND r.read_at IS NOT NULL AND r.generation <> c.generation)`
	if err := rehome(ctx, tx, "source_id = ?1 AND missing_since IS NULL AND category_id IN (SELECT c.id FROM library_categories c WHERE "+unlisted+")",
		sourceID); err != nil {
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE titles SET missing_since = ?2 WHERE source_id = ?1 AND missing_since IS NULL
			AND category_id IN (SELECT c.id FROM library_categories c WHERE `+unlisted+`)`, sourceID, formatTime(at)); err != nil {
		return fail(err)
	}
	if err := forgetPages(ctx, tx, unlisted, sourceID); err != nil {
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM titles WHERE source_id = ? AND missing_since IS NOT NULL AND missing_since < ?",
		sourceID, formatTime(at.Add(-LibraryGrace))); err != nil {
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx, portalTitleCounts, sourceID); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// forgetPages has every page of some of a portal's categories read again,
// and the categories read ahead from their start: those of a portal whose
// address or box changed, and those that it stopped listing, whose titles
// are marked missing, for when it lists them again. which is a condition on
// a category c.
func forgetPages(ctx context.Context, tx *sql.Tx, which string, args ...any) error {
	for _, query := range []string{
		// What a page held stays, for when the portal cannot be read now.
		`UPDATE portal_pages SET read_at = '1970-01-01T00:00:00Z'
			WHERE category_id IN (SELECT c.id FROM library_categories c WHERE ` + which + `)`,
		`UPDATE library_categories AS c SET ahead_from = NULL, ahead_at = NULL, ahead_checked = NULL, ahead_total = NULL
			WHERE ` + which,
	} {
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

// AheadCounts says how far reading a portal's films and series ahead is.
type AheadCounts struct {
	Picked     int // the categories picked for players, in any state
	Categories int // those of them that are read ahead
	Whole      int // of those, the ones that were read whole
	Titles     int // the films and series of them read so far
	// Pages is how many pages are still to be read, of the categories whose
	// first page was; those of the others are not known yet.
	Pages int
}

// AheadCounts counts how far reading a portal's films and series ahead is.
func (s *Store) AheadCounts(ctx context.Context, sourceID int64) (AheadCounts, error) {
	var n AheadCounts
	fail := func(err error) (AheadCounts, error) {
		return n, fmt.Errorf("store: how far portal %d is read ahead: %w", sourceID, err)
	}
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM source_categories WHERE source_id = ? AND ahead = 1", sourceID).Scan(&n.Picked); err != nil || n.Picked == 0 {
		if err != nil {
			return fail(err)
		}
		return n, nil
	}
	categories, err := s.AheadCategories(ctx, sourceID)
	if err != nil {
		return fail(err)
	}
	read := map[int64]int{}
	if err := eachRow(ctx, s.db, `SELECT p.category_id, count(*) FROM portal_pages p JOIN library_categories c ON c.id = p.category_id
		WHERE c.source_id = ? AND p.read_at >= c.ahead_from GROUP BY p.category_id`, []any{sourceID}, func(rows *sql.Rows) error {
		var id int64
		var pages int
		err := rows.Scan(&id, &pages)
		read[id] = pages
		return err
	}); err != nil {
		return fail(err)
	}
	for _, c := range categories {
		n.Categories++
		if !c.At.IsZero() {
			n.Whole++
		}
		if c.At.IsZero() || !c.From.IsZero() {
			n.Pages += max(0, (c.Total+PortalPageSize-1)/PortalPageSize-read[c.ID])
		}
	}
	err = s.db.QueryRowContext(ctx, `SELECT count(DISTINCT p.title_id)
		FROM portal_titles p JOIN library_categories c ON c.id = p.category_id JOIN sources s ON s.id = c.source_id
			JOIN titles t ON t.id = p.title_id
		WHERE c.source_id = ? AND t.missing_since IS NULL AND `+portalCategoryShown+` AND `+aheadPicked, sourceID).Scan(&n.Titles)
	if err != nil {
		return fail(err)
	}
	return n, nil
}

// PlayerShelves returns the shelves of films or of series for a player that
// takes whole lists: those of Shelves, but of a Stalker portal's only the
// categories picked for players. A portal without a series module lists its
// series among its films (D77), so a shelf of its films that has series is
// one of series too, and is none of films once it was read whole and has no
// film.
func (s *Store) PlayerShelves(ctx context.Context, kind string, u Sources) ([]Shelf, error) {
	all, err := s.Shelves(ctx, kind, u)
	if err != nil {
		return nil, err
	}
	type holds struct{ films, series, whole bool }
	picked := map[int64]holds{}
	has := func(kind string) string {
		return `EXISTS (SELECT 1 FROM portal_titles p JOIN titles t ON t.id = p.title_id
			WHERE p.category_id = c.id AND t.kind = '` + kind + `' AND t.missing_since IS NULL)`
	}
	if err := eachRow(ctx, s.db, `
		SELECT c.id, `+has(KindMovie)+`, `+has(KindSeries)+`, c.ahead_at IS NOT NULL
		FROM library_categories c JOIN sources s ON s.id = c.source_id
		WHERE `+portalCategoryShown+` AND `+aheadPicked, nil, func(rows *sql.Rows) error {
		var id int64
		var h holds
		err := rows.Scan(&id, &h.films, &h.series, &h.whole)
		picked[id] = h
		return err
	}); err != nil {
		return nil, fmt.Errorf("store: %s shelves for players: %w", kind, err)
	}
	out := make([]Shelf, 0, len(all))
	for _, sh := range all {
		h, ok := picked[sh.ID]
		if !sh.Portal || ok && !(kind == KindMovie && h.whole && h.series && !h.films) {
			out = append(out, sh)
		}
	}
	if kind != KindSeries || len(picked) == 0 {
		return out, nil
	}
	films, err := s.Shelves(ctx, KindMovie, u)
	if err != nil {
		return nil, err
	}
	for _, sh := range films {
		if sh.Portal && picked[sh.ID].series {
			out = append(out, sh)
		}
	}
	return out, nil
}

// PortalCategoriesOf returns the IDs of a portal's categories whose pages
// listed a title.
func (s *Store) PortalCategoriesOf(ctx context.Context, titleID int64) ([]int64, error) {
	var out []int64
	err := eachRow(ctx, s.db, "SELECT category_id FROM portal_titles WHERE title_id = ? ORDER BY category_id", []any{titleID}, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		out = append(out, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: categories of title %d: %w", titleID, err)
	}
	return out, nil
}
