// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// What the administrator sets of the films and series that devices see
// (D79): shelves hidden, renamed, locked (D85) or put in a place of their
// own, and titles hidden or locked. The settings outlast the reads of the
// sources, as the lineup's do.

// MaxShelfName is the longest name, in characters, that a shelf can be
// given.
const MaxShelfName = 100

// ErrBadName is why a shelf cannot be given a name: it is empty once
// trimmed, too long, or holds control characters.
var ErrBadName = errors.New("store: a shelf's name must be 1 to 100 characters, without control characters")

// LibraryShelf is a shelf of films or of series as the admin lists it.
type LibraryShelf struct {
	ID int64 // as Shelf's, which devices know it by
	// Key is the shelf's in its settings: name:<its name> for a shelf that
	// merges the categories of that name, category:<its ID> for a portal's
	// (D77).
	Key       string
	Own       string   // the name its sources give it
	Name      string   // the name devices see it by: Own, or the administrator's
	SourceIDs []int64  // the sources whose categories it holds
	Sources   []string // their names
	// Titles counts its titles, hidden ones too; for a portal's, those read
	// so far. HiddenTitles counts those the administrator hid one by one.
	Titles       int
	HiddenTitles int
	Total        int // for a portal's, how many items the portal says it holds; -1 if not known or not a portal's
	Portal       bool
	Ahead        bool // a portal's that is picked for players, and read in the background (D204)
	Hidden       bool // the administrator hid it
	Locked       bool // the administrator locked it, and every title on it (D85)
	Placed       bool // the administrator put it in a place of its own
	// Transcode is what the administrator set of its titles' transcoding
	// (D150).
	Transcode Transcode
}

// Renamed reports whether the administrator gave the shelf a name.
func (sh LibraryShelf) Renamed() bool { return sh.Name != sh.Own }

// LibraryShelves returns the shelves of films or of series that the admin
// lists, hidden ones too, in the order that devices see them in.
func (s *Store) LibraryShelves(ctx context.Context, kind string) ([]LibraryShelf, error) {
	if err := checkKind(kind); err != nil {
		return nil, err
	}
	names, err := s.sourceNames(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, own, COALESCE(given, own), srcs, n, hid, total, portal, ahead, off, lock, place, tc FROM (
			SELECT min(c.id) AS id, c.name AS own, max(ss.name) AS given, group_concat(DISTINCT c.source_id) AS srcs,
				count(t.id) AS n, count(CASE WHEN t.hidden = 1 THEN 1 END) AS hid, -1 AS total, 0 AS portal, 0 AS ahead,
				COALESCE(max(ss.hidden), 0) AS off, COALESCE(max(ss.locked), 0) AS lock, max(ss.position) AS place,
				max(ss.transcode) AS tc, min(c.source_id) AS src, min(c.position) AS pos
			FROM library_categories c
				JOIN titles t ON t.category_id = c.id
				JOIN sources s ON s.id = t.source_id
				LEFT JOIN shelf_settings ss ON ss.kind = c.kind AND ss.shelf = 'name:' || c.name
			WHERE c.kind = ? AND `+libraryListed+` AND `+mergedShelf+`
			GROUP BY c.name
			UNION ALL
			SELECT c.id, c.name, ss.name, CAST(c.source_id AS TEXT),
				(SELECT count(*) FROM titles t WHERE t.category_id = c.id AND t.missing_since IS NULL AND t.position > 0),
				(SELECT count(*) FROM titles t WHERE t.category_id = c.id AND t.missing_since IS NULL AND t.position > 0 AND t.hidden = 1),
				COALESCE(c.total, -1), 1, `+aheadPicked+`, COALESCE(ss.hidden, 0), COALESCE(ss.locked, 0), ss.position, ss.transcode, c.source_id, c.position
			FROM library_categories c JOIN sources s ON s.id = c.source_id
				LEFT JOIN shelf_settings ss ON ss.kind = c.kind AND ss.shelf = 'category:' || c.id
			WHERE c.kind = ? AND `+portalCategoryListed+` AND COALESCE(c.total, -1) <> 0)
		ORDER BY place IS NULL, place, src, pos, own`, kind, kind)
	if err != nil {
		return nil, fmt.Errorf("store: %s shelves for the admin: %w", kind, err)
	}
	defer rows.Close()
	out := []LibraryShelf{}
	for rows.Next() {
		var sh LibraryShelf
		var srcs string
		var place sql.NullInt64
		var tc sql.NullString
		if err := rows.Scan(&sh.ID, &sh.Own, &sh.Name, &srcs, &sh.Titles, &sh.HiddenTitles, &sh.Total, &sh.Portal, &sh.Ahead,
			&sh.Hidden, &sh.Locked, &place, &tc); err != nil {
			return nil, fmt.Errorf("store: %s shelves for the admin: %w", kind, err)
		}
		sh.Placed = place.Valid
		sh.Transcode = transcodeOf(tc)
		sh.Key = shelfKey(sh.Portal, sh.ID, sh.Own)
		for _, f := range strings.Split(srcs, ",") {
			if id, err := strconv.ParseInt(f, 10, 64); err == nil {
				sh.SourceIDs = append(sh.SourceIDs, id)
				sh.Sources = append(sh.Sources, names[id])
			}
		}
		out = append(out, sh)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: %s shelves for the admin: %w", kind, err)
	}
	return out, nil
}

// shelfKey returns a shelf's key in its settings.
func shelfKey(portal bool, id int64, name string) string {
	if portal {
		return "category:" + strconv.FormatInt(id, 10)
	}
	return "name:" + name
}

// sourceNames returns the sources' names by ID.
func (s *Store) sourceNames(ctx context.Context) (map[int64]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, name FROM sources")
	if err != nil {
		return nil, fmt.Errorf("store: sources' names: %w", err)
	}
	defer rows.Close()
	names := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("store: sources' names: %w", err)
		}
		names[id] = name
	}
	return names, rows.Err()
}

// LibraryShelf returns the shelf of films or of series that the admin
// lists with the given ID, and ErrNotFound if there is none.
func (s *Store) LibraryShelf(ctx context.Context, kind string, id int64) (LibraryShelf, error) {
	shelves, err := s.LibraryShelves(ctx, kind)
	if err != nil {
		return LibraryShelf{}, err
	}
	for _, sh := range shelves {
		if sh.ID == id {
			return sh, nil
		}
	}
	return LibraryShelf{}, ErrNotFound
}

// changeShelf changes what is set of a shelf with set, an SQL assignment
// with its arguments, and drops a shelf's settings once they hold nothing.
func (s *Store) changeShelf(ctx context.Context, what, kind, key, set string, args ...any) error {
	if err := checkKind(kind); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO shelf_settings (kind, shelf) VALUES (?, ?)
			ON CONFLICT (kind, shelf) DO NOTHING`, kind, key); err != nil {
			return fmt.Errorf("store: %s: %w", what, err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE shelf_settings SET "+set+" WHERE kind = ? AND shelf = ?",
			append(args, kind, key)...); err != nil {
			return fmt.Errorf("store: %s: %w", what, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM shelf_settings
			WHERE kind = ? AND shelf = ? AND hidden = 0 AND locked = 0 AND name IS NULL AND position IS NULL AND transcode IS NULL`,
			kind, key); err != nil {
			return fmt.Errorf("store: %s: %w", what, err)
		}
		return nil
	})
}

// SetShelfHidden hides a shelf of films or of series from devices, with
// every title on it, or shows it again. key is the shelf's LibraryShelf.Key.
func (s *Store) SetShelfHidden(ctx context.Context, kind, key string, hidden bool) error {
	return s.changeShelf(ctx, "hide a shelf", kind, key, "hidden = ?", hidden)
}

// SetShelfLocked locks a shelf of films or of series, with every title on
// it, so that devices need the parental PIN to play them (D85), or unlocks
// it. key is the shelf's LibraryShelf.Key.
func (s *Store) SetShelfLocked(ctx context.Context, kind, key string, locked bool) error {
	return s.changeShelf(ctx, "lock a shelf", kind, key, "locked = ?", locked)
}

// RenameShelf gives a shelf of films or of series the name that devices
// see it by; "" gives it back its sources' name. It fails with ErrBadName
// for a name that cannot be one.
func (s *Store) RenameShelf(ctx context.Context, kind, key, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return s.changeShelf(ctx, "rename a shelf", kind, key, "name = NULL")
	}
	if utf8.RuneCountInString(name) > MaxShelfName || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ErrBadName
	}
	if own, ok := strings.CutPrefix(key, "name:"); ok && own == name {
		return s.changeShelf(ctx, "rename a shelf", kind, key, "name = NULL")
	}
	return s.changeShelf(ctx, "rename a shelf", kind, key, "name = ?", name)
}

// PlaceShelves puts shelves of films or of series in an order of their
// own: those whose keys are given, in that order, from the first; the
// others after them, in their sources' order. No keys gives every shelf back
// its sources' order.
func (s *Store) PlaceShelves(ctx context.Context, kind string, keys []string) error {
	if err := checkKind(kind); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE shelf_settings SET position = NULL WHERE kind = ?", kind); err != nil {
			return fmt.Errorf("store: place shelves: %w", err)
		}
		for i, key := range keys {
			if _, err := tx.ExecContext(ctx, `INSERT INTO shelf_settings (kind, shelf, position) VALUES (?, ?, ?)
				ON CONFLICT (kind, shelf) DO UPDATE SET position = excluded.position`, kind, key, i+1); err != nil {
				return fmt.Errorf("store: place shelves: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM shelf_settings
			WHERE kind = ? AND hidden = 0 AND locked = 0 AND name IS NULL AND position IS NULL AND transcode IS NULL`, kind); err != nil {
			return fmt.Errorf("store: place shelves: %w", err)
		}
		return nil
	})
}

// AdminTitle is a film or a series as the admin lists it. Its Locked says
// whether devices need the PIN for it, for whatever reason.
type AdminTitle struct {
	TitleRow
	SourceID int64
	Source   string // its source's name
	Shelf    string // its category's name, as its source gives it; "" if none
	Hidden   bool   // the administrator hid it
	Own      bool   // the administrator locked it, rather than its shelf (D85)
	Adult    bool   // its source marks it for adults (D86)
	// TranscodeOwn is what the administrator set of its transcoding, and
	// Transcode what wins for it, which TranscodeBy says: its own, its
	// shelf's, or films' and series' (D150).
	TranscodeOwn Transcode
	Transcode    Transcode
	TranscodeBy  string
}

// adminTitleColumns are what the admin lists of a title beyond its row.
const adminTitleColumns = `s.id, s.name, COALESCE(c.name, ''), t.hidden, t.locked, t.adult, t.transcode, ` +
	shelfTranscodeSQL + `, ` + vodTranscodeSQL

func scanAdminTitle(row rowScanner) (AdminTitle, error) {
	var a AdminTitle
	var own, shelf, all sql.NullString
	r, err := scanTitleRow(row, &a.SourceID, &a.Source, &a.Shelf, &a.Hidden, &a.Own, &a.Adult, &own, &shelf, &all)
	a.TitleRow = r
	a.TranscodeOwn = transcodeOf(own)
	a.Transcode, a.TranscodeBy = resolveTitleTranscode(own, shelf, all)
	return a, err
}

// TitleList is a list of the films and series that the admin shows apart.
type TitleList string

// The lists of titles.
const (
	TitlesRecent   TitleList = "recent"    // added since TitleQuery.Since
	TitlesNoPoster TitleList = "no_poster" // with no poster, or one that did not load
	TitlesHidden   TitleList = "hidden"    // hidden one by one
)

// ByYear orders titles by their year, the latest first, for AdminTitles.
const ByYear = "year"

// TitleQuery says which films and series AdminTitles returns, and in what
// order.
type TitleQuery struct {
	Kind  string        // KindMovie or KindSeries, "" for both
	Shelf *LibraryShelf // those on a shelf of the kind, nil for all
	List  TitleList     // those of a list, "" for all
	Since time.Time     // for TitlesRecent
	Text  string        // those whose names hold it, whatever its case and accents
	Order string        // ByName, which "" is too; ByAdded or ByYear
}

// noPosterSQL is true of a title t that has no poster to show: none at all,
// or one that did not load.
var noPosterSQL = `(t.poster_shown = '' OR NOT ` + loadsSQL("t.poster_shown") + `)`

// where returns the condition of the titles t that a query is for, of a
// source s, with its arguments.
func (q TitleQuery) where() (string, []any, error) {
	where, args := libraryListed, []any{}
	if q.Kind != "" {
		if err := checkKind(q.Kind); err != nil {
			return "", nil, err
		}
		where += " AND t.kind = ?"
		args = append(args, q.Kind)
	} else {
		where += " AND t.kind IN ('" + KindMovie + "', '" + KindSeries + "')"
	}
	switch {
	case q.Shelf == nil:
	case q.Shelf.Portal:
		where += " AND t.category_id = ? AND t.position > 0"
		args = append(args, q.Shelf.ID)
	default:
		where += " AND t.category_id IN (SELECT id FROM library_categories WHERE kind = ? AND name = ?) AND " + mergedShelf
		args = append(args, q.Kind, q.Shelf.Own)
	}
	switch q.List {
	case "":
	case TitlesRecent:
		where += " AND t.added_at >= ?"
		args = append(args, q.Since.Unix())
	case TitlesNoPoster:
		where += " AND " + noPosterSQL
	case TitlesHidden:
		where += " AND t.hidden = 1"
	default:
		return "", nil, fmt.Errorf("store: there is no list of titles named %q", q.List)
	}
	if text := strings.TrimSpace(q.Text); text != "" {
		where += ` AND ` + titleFolded + ` LIKE ? ESCAPE '\'`
		args = append(args, likeText(text))
	}
	return where, args, nil
}

// AdminTitles returns a page of the films and series that the admin lists,
// hidden ones too: those that q is for, from offset, at most limit of them;
// and how many there are in all.
func (s *Store) AdminTitles(ctx context.Context, q TitleQuery, offset, limit int) ([]AdminTitle, int, error) {
	where, args, err := q.where()
	if err != nil {
		return nil, 0, err
	}
	const from = ` FROM titles t JOIN sources s ON s.id = t.source_id
		LEFT JOIN library_categories c ON c.id = t.category_id WHERE `
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*)"+from+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: titles for the admin: %w", err)
	}
	order := "t.name COLLATE NOCASE, t.id"
	switch q.Order {
	case ByAdded:
		order = "t.added_at DESC, t.source_id, t.position, t.id"
	case ByYear:
		order = "t.year DESC, " + order
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+titleRowColumns+`, `+adminTitleColumns+
		from+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, max(0, limit), max(0, offset))...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: titles for the admin: %w", err)
	}
	defer rows.Close()
	out := []AdminTitle{}
	for rows.Next() {
		a, err := scanAdminTitle(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("store: titles for the admin: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: titles for the admin: %w", err)
	}
	return out, total, nil
}

// TitleCounts counts the films, or the series, that the admin lists.
type TitleCounts struct {
	All      int
	Recent   int // of TitlesRecent
	NoPoster int // of TitlesNoPoster
	Hidden   int // of TitlesHidden
}

// AdminTitleCounts counts the films and the series that the admin lists.
// since is TitleQuery.Since.
func (s *Store) AdminTitleCounts(ctx context.Context, since time.Time) (films, series TitleCounts, err error) {
	err = eachRow(ctx, s.db, `
		SELECT t.kind, count(*), COALESCE(sum(t.added_at >= ?), 0), COALESCE(sum(`+noPosterSQL+`), 0), COALESCE(sum(t.hidden), 0)
		FROM titles t JOIN sources s ON s.id = t.source_id
		WHERE t.kind IN ('`+KindMovie+`', '`+KindSeries+`') AND `+libraryListed+` GROUP BY t.kind`, []any{since.Unix()},
		func(rows *sql.Rows) error {
			var kind string
			var n TitleCounts
			if err := rows.Scan(&kind, &n.All, &n.Recent, &n.NoPoster, &n.Hidden); err != nil {
				return err
			}
			if kind == KindSeries {
				series = n
			} else {
				films = n
			}
			return nil
		})
	if err != nil {
		return films, series, fmt.Errorf("store: count the titles for the admin: %w", err)
	}
	return films, series, nil
}

// SetTitlesHidden hides films or series from devices, or shows them again,
// and returns how many of them there were.
func (s *Store) SetTitlesHidden(ctx context.Context, ids []int64, hidden bool) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			res, err := tx.ExecContext(ctx, "UPDATE titles SET hidden = ? WHERE id = ?", hidden, id)
			if err != nil {
				return fmt.Errorf("store: hide a title: %w", err)
			}
			k, _ := res.RowsAffected()
			n += int(k)
		}
		return nil
	})
	return n, err
}

// SetTitlesLocked locks films or series, so that devices need the parental
// PIN to play them (D85), or unlocks them, and returns how many of them
// there were. A title on a locked shelf stays locked.
func (s *Store) SetTitlesLocked(ctx context.Context, ids []int64, locked bool) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			res, err := tx.ExecContext(ctx, "UPDATE titles SET locked = ? WHERE id = ?", locked, id)
			if err != nil {
				return fmt.Errorf("store: lock a title: %w", err)
			}
			k, _ := res.RowsAffected()
			n += int(k)
		}
		return nil
	})
	return n, err
}

// LibraryLocks counts the shelves of films and of series that the
// administrator locked, and the titles locked one by one (D85).
func (s *Store) LibraryLocks(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM shelf_settings WHERE locked = 1)
		+ (SELECT count(*) FROM titles WHERE locked = 1 AND missing_since IS NULL)`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: locks on films and series: %w", err)
	}
	return n, nil
}

// AdminTitleByID returns a film or a series that the admin lists, hidden or
// not, and ErrNotFound if there is none.
func (s *Store) AdminTitleByID(ctx context.Context, id int64) (AdminTitle, error) {
	a, err := scanAdminTitle(s.db.QueryRowContext(ctx, `SELECT `+titleRowColumns+`, `+adminTitleColumns+`
		FROM titles t JOIN sources s ON s.id = t.source_id LEFT JOIN library_categories c ON c.id = t.category_id
		WHERE t.id = ? AND `+libraryListed, id))
	if errors.Is(err, sql.ErrNoRows) {
		return AdminTitle{}, ErrNotFound
	}
	if err != nil {
		return AdminTitle{}, fmt.Errorf("store: title %d for the admin: %w", id, err)
	}
	return a, nil
}

// Where a title's poster comes from.
const (
	PosterFromSource = "source" // its source gave it
	PosterFromTMDB   = "tmdb"   // TMDB did, for one that its source lacks (D143)
)

// AdminTitlePage is a film or a series with all that the admin says of it.
type AdminTitlePage struct {
	AdminTitle
	Title Title // what Overscan knows of it, as devices are given it
	// PosterFrom is where its poster comes from, "" if it has none, and
	// PosterFailed says that the poster did not load.
	PosterFrom   string
	PosterFailed bool
	// CanPlayOwn says that a channel of the household's own can play it
	// (D157).
	CanPlayOwn bool
	// Seasons and Episodes count a series', as far as they were read.
	Seasons  int
	Episodes int
	Watched  []TitleWatched // the latest first
}

// TitleWatched is how far a profile got into a film, or into the episode of
// a series that it watched last.
type TitleWatched struct {
	Account string
	Profile string
	// Only says that the profile is its account's only one, whose name says
	// nothing.
	Only           bool
	Season, Number int // the episode's, 0 for a film
	Position       int // seconds into it; 0 once finished
	Duration       int // seconds, 0 if not known
	Finished       bool
	At             time.Time
}

// AdminTitlePageByID returns all that the admin says of a film or a series,
// hidden or not, and ErrNotFound if it lists none with the ID.
func (s *Store) AdminTitlePageByID(ctx context.Context, id int64) (AdminTitlePage, error) {
	var p AdminTitlePage
	var err error
	if p.AdminTitle, err = s.AdminTitleByID(ctx, id); err != nil {
		return p, err
	}
	if p.Title, err = s.titleWhere(ctx, id, libraryListed); err != nil {
		return p, err
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT CASE WHEN t.poster_shown = '' THEN '' WHEN t.poster_shown = t.poster_fill THEN ? ELSE ? END,
			t.poster_shown <> '' AND `+noPosterSQL+`, `+ownOnSQL+`,
			(SELECT count(DISTINCT e.season) FROM episodes e WHERE e.title_id = t.id AND e.missing_since IS NULL),
			(SELECT count(*) FROM episodes e WHERE e.title_id = t.id AND e.missing_since IS NULL)
		FROM titles t JOIN sources s ON s.id = t.source_id WHERE t.id = ?`, PosterFromTMDB, PosterFromSource, id).Scan(
		&p.PosterFrom, &p.PosterFailed, &p.CanPlayOwn, &p.Seasons, &p.Episodes)
	if err != nil {
		return p, fmt.Errorf("store: title %d for the admin: %w", id, err)
	}
	p.Watched, err = s.titleWatched(ctx, id)
	return p, err
}

// titleWatched returns how far each profile got into a title, the latest
// first: into a series, by the episode that the profile watched last.
func (s *Store) titleWatched(ctx context.Context, id int64) ([]TitleWatched, error) {
	var out []TitleWatched
	seen := map[int64]bool{}
	err := eachRow(ctx, s.db, `
		SELECT p.profile_id, a.name, f.name, (SELECT count(*) FROM profiles o WHERE o.account_id = a.id) = 1,
			COALESCE(e.season, 0), COALESCE(e.number, 0), p.position, p.duration, p.finished, p.watched_at
		FROM progress p JOIN profiles f ON f.id = p.profile_id JOIN accounts a ON a.id = f.account_id
			LEFT JOIN episodes e ON e.id = p.episode_id
		WHERE p.title_id = ?
		ORDER BY p.watched_at DESC, p.episode_id DESC, p.profile_id`, []any{id},
		func(rows *sql.Rows) error {
			var w TitleWatched
			var profile, at int64
			if err := rows.Scan(&profile, &w.Account, &w.Profile, &w.Only, &w.Season, &w.Number, &w.Position, &w.Duration,
				&w.Finished, &at); err != nil {
				return err
			}
			w.At = timeOrZero(at)
			if !seen[profile] {
				seen[profile] = true
				out = append(out, w)
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store: who watched title %d: %w", id, err)
	}
	return out, nil
}
