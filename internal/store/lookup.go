// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/source"
)

// Looking up posters in the background (D183, schema 64). A film or series
// of an Xtream server that its list gives no usable poster often has one in
// its details, which Overscan otherwise reads only once a device opens it.
// Where the administrator turns it on for a source, the library asks about
// such titles one at a time, in the order in which viewers come upon them;
// this says which, and keeps when it asked.

const (
	// lookupStride is how many titles of a list are looked up before the
	// next list's.
	lookupStride = 20
	// lookupNewFilms and lookupNewSeries are how lately a film was added, or
	// a series gained an episode, for it to be looked up before the rest.
	lookupNewFilms  = 30 * 24 * time.Hour
	lookupNewSeries = 14 * 24 * time.Hour
)

// SetPosterLookup sets whether an Xtream source's posters are looked up in
// the background.
func (s *Store) SetPosterLookup(ctx context.Context, sourceID int64, on bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE sources SET poster_lookup = ? WHERE id = ? AND type = ?", on, sourceID, source.TypeXtream)
	if err != nil {
		return fmt.Errorf("store: source %d's lookup of posters: %w", sourceID, err)
	}
	return mustAffect(res)
}

// LookupSources returns the sources whose posters are looked up in the
// background: the enabled Xtream servers that the administrator turned it
// on for.
func (s *Store) LookupSources(ctx context.Context) ([]ArtSource, error) {
	var out []ArtSource
	err := eachRow(ctx, s.db, `SELECT id, type, user_agent, public_only FROM sources
		WHERE enabled = 1 AND poster_lookup = 1 AND type = '`+source.TypeXtream+`' ORDER BY id`, nil, func(rows *sql.Rows) error {
		var src ArtSource
		if err := rows.Scan(&src.ID, &src.Type, &src.UserAgent, &src.PublicOnly); err != nil {
			return err
		}
		out = append(out, src)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: sources whose posters are looked up: %w", err)
	}
	return out, nil
}

// lookupTitlesSQL finds the titles t of the source ?1 that may be looked up:
// those that devices see without a PIN and that are not marked for adults.
// due says whether to: the title has no poster, or one that did not load,
// and neither a device nor a lookup had its details read since ?2.
const lookupTitlesSQL = `
	SELECT t.id, t.kind, t.category_id, t.added_at, t.position, t.looked_up_at, t.poster_shown, t.poster_found,
		(t.poster_shown = '' OR EXISTS
				(SELECT 1 FROM picture_checks pc WHERE pc.source_id = t.source_id AND pc.address = t.poster_shown))
			AND (t.details_at IS NULL OR t.details_at < ?2) AND (t.looked_up_at IS NULL OR t.looked_up_at < ?2) AS due
	FROM titles t JOIN sources s ON s.id = t.source_id
	WHERE t.source_id = ?1 AND t.adult = 0 AND ` + libraryShown + ` AND NOT ` + titleLocked

// LookupTitles returns the IDs of up to limit titles of a source to look up,
// in order, leaving out those whose details were read since before, by a
// lookup or for a device. The order is that of the lists that viewers scroll
// through: the films added lately, each category of films, the series with
// new episodes, and each category of series; the first lookupStride titles
// of every list come before the next of any.
func (s *Store) LookupTitles(ctx context.Context, sourceID int64, before, now time.Time, limit int) ([]int64, error) {
	var out []int64
	seen := map[int64]bool{}
	// A new title is in two lists, so that twice the limit is enough.
	err := eachRow(ctx, s.db, `
		WITH shown AS MATERIALIZED (`+lookupTitlesSQL+`),
		listed AS (
			SELECT id, due, kind, 0 AS list, 0 AS category,
					row_number() OVER (PARTITION BY kind ORDER BY added_at DESC, position) - 1 AS place
				FROM shown WHERE added_at >= CASE kind WHEN '`+KindMovie+`' THEN ?3 ELSE ?4 END
			UNION ALL
			SELECT sh.id, sh.due, sh.kind, CASE WHEN c.id IS NULL THEN 2 ELSE 1 END, COALESCE(c.position, 0),
					row_number() OVER (PARTITION BY sh.kind, sh.category_id ORDER BY sh.added_at DESC, sh.position) - 1
				FROM shown sh LEFT JOIN library_categories c ON c.id = sh.category_id)
		SELECT id FROM listed WHERE due
		ORDER BY place / `+strconv.Itoa(lookupStride)+`, kind = '`+KindSeries+`', list, category, place LIMIT ?5`,
		[]any{sourceID, formatTime(before), now.Add(-lookupNewFilms).Unix(), now.Add(-lookupNewSeries).Unix(), 2 * limit},
		func(rows *sql.Rows) error {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			if !seen[id] && len(out) < limit {
				seen[id] = true
				out = append(out, id)
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store: titles of source %d to look up: %w", sourceID, err)
	}
	return out, nil
}

// SetLookedUp records that a lookup asked a source about a title.
func (s *Store) SetLookedUp(ctx context.Context, titleID int64, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, "UPDATE titles SET looked_up_at = ? WHERE id = ?", formatTime(at), titleID); err != nil {
		return fmt.Errorf("store: lookup of title %d: %w", titleID, err)
	}
	return nil
}

// LookupCounts says how far the lookups of a source's posters are.
type LookupCounts struct {
	Asked int // the titles that it was asked about
	Found int // of those, the ones that show a poster that their details name
	Left  int // the titles to ask about now
}

// LookupCounts counts a source's lookups, of the titles that may be looked
// up. before is as for LookupTitles.
func (s *Store) LookupCounts(ctx context.Context, sourceID int64, before time.Time) (LookupCounts, error) {
	var n LookupCounts
	err := s.db.QueryRowContext(ctx, `WITH shown AS (`+lookupTitlesSQL+`)
		SELECT count(looked_up_at), COALESCE(sum(looked_up_at IS NOT NULL AND poster_shown <> '' AND poster_shown = poster_found), 0),
			COALESCE(sum(due), 0) FROM shown`, sourceID, formatTime(before)).Scan(&n.Asked, &n.Found, &n.Left)
	if err != nil {
		return n, fmt.Errorf("store: lookups of source %d: %w", sourceID, err)
	}
	return n, nil
}
