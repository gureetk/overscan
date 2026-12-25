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

// The posters of films and series.
//
// A title has up to three: the one that its source's list gives
// (titles.poster), the one that its details name once a device opened it
// (titles.poster_found), and TMDB's (titles.poster_fill). The one that every
// device and player is given is chosen as they change, and kept
// (titles.poster_shown), so that a title has the same poster wherever it is
// listed (D179, schema 62). The posters of an Xtream server or a Stalker
// portal need the choice most: some do not load, and one that many titles
// share is a placeholder.
//
// TMDB's are for those titles too (D143, schema 51). Where the administrator
// turns them on, and has given TMDB's key (D88), a title with no usable
// poster of its source's gets TMDB's, and TMDB's wide picture where it has
// none of its own. What TMDB gives is kept apart from what the source gives,
// so that a read of the source never loses it, and a source's picture that
// comes right takes its place again.

// settingTMDBPictures is "1" if providers' titles take TMDB's pictures
// where theirs want replacing; off until it is set.
const settingTMDBPictures = "tmdb_pictures"

// SharedPicture is how many of a source's films, or of its series, have
// the same poster for it to count as a placeholder, and how many of its
// channels the same logo (D185).
const SharedPicture = 10

// sharedPictureText is SharedPicture in a query.
const sharedPictureText = "10"

// sharersSQL finds the titles of a source and a kind that have an address as
// their poster, in their lists or their details, each by an index; all three
// are SQL.
func sharersSQL(sourceID, kind, address string) string {
	of := `SELECT 1 FROM titles sp WHERE sp.source_id = ` + sourceID + ` AND sp.kind = ` + kind + ` AND sp.missing_since IS NULL`
	return of + ` AND sp.poster = ` + address + ` UNION ALL ` +
		of + ` AND sp.poster_found = ` + address + ` AND sp.poster_found <> '' AND sp.poster_found <> sp.poster`
}

// fewShareSQL is true of an address, a column of a title t, that is there
// and that fewer than SharedPicture of the source's titles of its kind
// have. It looks at SharedPicture of them at the most.
func fewShareSQL(column string) string {
	n := strconv.Itoa(SharedPicture)
	return `(` + column + ` <> '' AND
		(SELECT count(*) FROM (` + sharersSQL("t.source_id", "t.kind", column) + ` LIMIT ` + n + `)) < ` + n + `)`
}

// sharedPostersSQL finds the placeholders of the source and kind that are a
// statement's first two arguments, once for all of its titles, and
// notSharedSQL is then fewShareSQL.
var sharedPostersSQL = `WITH shared AS MATERIALIZED (SELECT address FROM (
		SELECT poster AS address FROM titles WHERE source_id = ?1 AND kind = ?2 AND missing_since IS NULL AND poster <> ''
		UNION ALL
		SELECT poster_found FROM titles WHERE source_id = ?1 AND kind = ?2 AND missing_since IS NULL AND poster_found <> ''
			AND poster_found <> poster)
	GROUP BY address HAVING count(*) >= ` + strconv.Itoa(SharedPicture) + `) `

func notSharedSQL(column string) string {
	return `(` + column + ` <> '' AND ` + column + ` NOT IN (SELECT address FROM shared))`
}

// loadsSQL is true of an address, a column of a title t, that is not
// recorded as one that did not load.
func loadsSQL(column string) string {
	return `NOT EXISTS (SELECT 1 FROM picture_checks pc WHERE pc.source_id = t.source_id AND pc.address = ` + column + `)`
}

// ownPosterSQL is true of a title t with a poster of its source's that can
// be shown. few is fewShareSQL or notSharedSQL.
func ownPosterSQL(few func(string) string) string {
	return `(` + few("t.poster") + ` AND ` + loadsSQL("t.poster") + `
		OR ` + few("t.poster_found") + ` AND ` + loadsSQL("t.poster_found") + `)`
}

// settlePostersSQL chooses the poster that each title t is shown with, of
// the titles for which where is true. A poster that did not load is shown
// where there is no other, since its server may give it again; a
// placeholder never is.
func settlePostersSQL(few func(string) string, where string) string {
	return `UPDATE titles SET poster_shown = chosen.poster FROM (
			SELECT t.id, CASE
				WHEN s.type NOT IN ('` + source.TypeXtream + `', '` + source.TypeStalker + `') THEN
					CASE WHEN t.poster <> '' THEN t.poster ELSE t.poster_found END
				WHEN ` + few("t.poster") + ` AND ` + loadsSQL("t.poster") + ` THEN t.poster
				WHEN ` + few("t.poster_found") + ` AND ` + loadsSQL("t.poster_found") + ` THEN t.poster_found
				WHEN t.poster_fill <> '' THEN t.poster_fill
				WHEN ` + few("t.poster") + ` THEN t.poster
				ELSE '' END AS poster
			FROM titles t JOIN sources s ON s.id = t.source_id WHERE ` + where + `) chosen
		WHERE titles.id = chosen.id AND titles.poster_shown <> chosen.poster`
}

// titlesOfPosterSQL finds the titles of the source that is a statement's
// first argument that have the address that is its second as a poster of
// their source's, by the index of each column.
const titlesOfPosterSQL = `SELECT id FROM titles WHERE source_id = ?1 AND kind IN ('` + KindMovie + `', '` + KindSeries + `')
		AND poster = ?2
	UNION ALL
	SELECT id FROM titles WHERE source_id = ?1 AND kind IN ('` + KindMovie + `', '` + KindSeries + `')
		AND poster_found = ?2 AND poster_found <> ''`

// Which titles settlePosters chooses posters for.
var (
	settleKindSQL    = sharedPostersSQL + settlePostersSQL(notSharedSQL, `t.source_id = ?1 AND t.kind = ?2`)
	settleTitleSQL   = settlePostersSQL(fewShareSQL, `t.id = ?`)
	settleAddressSQL = settlePostersSQL(fewShareSQL, `t.id IN (`+titlesOfPosterSQL+`)`)
	settleFillsSQL   = settlePostersSQL(fewShareSQL, `t.poster_fill <> '' OR t.poster_shown NOT IN ('', t.poster, t.poster_found)`)
)

// settlePosters chooses the posters of the titles that one of the
// statements above is for, by its arguments.
func settlePosters(ctx context.Context, db execer, query string, args ...any) error {
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("choose posters: %w", err)
	}
	return nil
}

// settleFound keeps the poster that a title's details name, the first of
// several that can be shown, and chooses its poster and those of the titles
// that share one with it now or did until now: the tenth to have a poster
// makes it a placeholder.
func settleFound(ctx context.Context, tx *sql.Tx, titleID int64, d TitleDetails) error {
	var sourceID int64
	var kind, before string
	if err := tx.QueryRowContext(ctx, "SELECT source_id, kind, poster_found FROM titles WHERE id = ?", titleID).Scan(
		&sourceID, &kind, &before); err != nil {
		return err
	}
	found := d.Poster
	if d.OtherPoster != "" {
		// The first is shown unless it cannot be and the other can.
		var first, other bool
		if err := tx.QueryRowContext(ctx, `SELECT `+fewShareSQL("t.poster")+` AND `+loadsSQL("t.poster")+`,
				`+fewShareSQL("t.poster_found")+` AND `+loadsSQL("t.poster_found")+`
			FROM (SELECT ? AS source_id, ? AS kind, ? AS poster, ? AS poster_found) t`,
			sourceID, kind, d.Poster, d.OtherPoster).Scan(&first, &other); err != nil {
			return err
		}
		if !first && other || d.Poster == "" {
			found = d.OtherPoster
		}
	}
	if found != before {
		if _, err := tx.ExecContext(ctx, "UPDATE titles SET poster_found = ? WHERE id = ?", found, titleID); err != nil {
			return err
		}
		for _, address := range []string{before, found} {
			if address == "" {
				continue
			}
			var share int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+sharersSQL("?1", "?2", "?3")+` LIMIT ?4)`,
				sourceID, kind, address, SharedPicture+1).Scan(&share); err != nil {
				return err
			}
			// Where more have it, it is a placeholder with or without this
			// title.
			if share <= SharedPicture {
				if err := settlePosters(ctx, tx, settleAddressSQL, sourceID, address); err != nil {
					return err
				}
			}
		}
	}
	return settlePosters(ctx, tx, settleTitleSQL, titleID)
}

// withBackdropFill gives a title's summary TMDB's wide picture where the
// title has none of its own.
func withBackdropFill(d *TitleDetails, sum *TitleSummary, backdropFill string) {
	if backdropFill != "" && sum.Backdrop == "" && (d == nil || d.Backdrop == "") {
		sum.Backdrop = backdropFill
	}
}

// TMDBPictures reports whether providers' titles take TMDB's pictures
// where theirs want replacing (D143). It is off until set.
func (s *Store) TMDBPictures(ctx context.Context) (bool, error) {
	v, _, err := s.setting(ctx, settingTMDBPictures)
	return v == "1", err
}

// SetTMDBPictures turns TMDB's pictures for providers' titles on or off.
// Off, every title shows its source's pictures again.
func (s *Store) SetTMDBPictures(ctx context.Context, on bool) error {
	if err := s.setSetting(ctx, settingTMDBPictures, onOff(on)); err != nil {
		return fmt.Errorf("store: TMDB's pictures: %w", err)
	}
	if !on {
		return s.inTx(ctx, func(tx *sql.Tx) error { return clearPictureFills(ctx, tx) })
	}
	return nil
}

// clearPictureFills gives every title its source's pictures again.
func clearPictureFills(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE titles SET poster_fill = '', backdrop_fill = '' WHERE poster_fill <> '' OR backdrop_fill <> ''`)
	if err == nil {
		err = settlePosters(ctx, tx, settleFillsSQL)
	}
	if err != nil {
		return fmt.Errorf("store: TMDB's pictures: %w", err)
	}
	return nil
}

// wantsPosterSQL is true of a title t whose source gives it no poster that
// can be shown: none, or only ones that did not load or that are
// placeholders.
var wantsPosterSQL = `NOT ` + ownPosterSQL(fewShareSQL)

// SettlePictures makes the pictures from TMDB of a source's films or
// series follow what their own pictures are now: a title whose own poster
// no longer wants replacing lets TMDB's go, and one whose poster wants
// replacing, and that TMDB found before, takes TMDB's. It returns how many
// titles let theirs go, and how many took TMDB's.
func (s *Store) SettlePictures(ctx context.Context, sourceID int64, kind string) (restored, filled int, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE titles AS t SET poster_fill = '', backdrop_fill = ''
			WHERE t.source_id = ? AND t.kind = ? AND (t.poster_fill <> '' OR t.backdrop_fill <> '') AND NOT `+wantsPosterSQL,
			sourceID, kind)
		if err != nil {
			return err
		}
		if restored, err = rowsAffected(res); err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `
			UPDATE titles AS t SET poster_fill = json_extract(tt.details, '$.details.poster'),
				backdrop_fill = COALESCE(json_extract(tt.details, '$.details.backdrop'), '')
			FROM tmdb_titles tt
			WHERE tt.source_id = t.source_id AND tt.kind = t.kind AND tt.key = t.source_key AND tt.tmdb_id <> 0
				AND COALESCE(json_extract(tt.details, '$.details.poster'), '') <> ''
				AND t.source_id = ? AND t.kind = ? AND t.missing_since IS NULL AND t.poster_fill = '' AND `+wantsPosterSQL,
			sourceID, kind)
		if err != nil {
			return err
		}
		if filled, err = rowsAffected(res); err != nil {
			return err
		}
		return settlePosters(ctx, tx, settleFillsSQL)
	})
	if err != nil {
		return 0, 0, fmt.Errorf("store: pictures of source %d: %w", sourceID, err)
	}
	return restored, filled, nil
}

// PictureWant is a title whose poster wants replacing, to look up on TMDB.
type PictureWant struct {
	TitleID int64
	Key     string // the source's ID for it
	Name    string
	Year    int   // 0 if not known
	TMDBID  int64 // the TMDB ID that its source gives, 0 if none
}

// PictureWants returns up to limit of a source's films or series whose
// posters want replacing and that TMDB is due to be asked about: never
// asked, or asked before missAfter and not found, in the source's order.
// Those that TMDB found take its pictures with SettlePictures.
func (s *Store) PictureWants(ctx context.Context, sourceID int64, kind string, missAfter time.Time, limit int) ([]PictureWant, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.source_key, t.name, t.year,
			CASE WHEN t.details IS NOT NULL THEN json_extract(t.details, '$.tmdb_id') END
		FROM titles t LEFT JOIN tmdb_titles tt ON tt.source_id = t.source_id AND tt.kind = t.kind AND tt.key = t.source_key
		WHERE t.source_id = ? AND t.kind = ? AND t.missing_since IS NULL AND t.poster_fill = ''
			AND (tt.key IS NULL OR tt.tmdb_id = 0 AND tt.checked_at < ?) AND `+wantsPosterSQL+`
		ORDER BY t.position LIMIT ?`, sourceID, kind, missAfter.Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: pictures of source %d: %w", sourceID, err)
	}
	defer rows.Close()
	var out []PictureWant
	for rows.Next() {
		var w PictureWant
		var id sql.NullInt64
		if err := rows.Scan(&w.TitleID, &w.Key, &w.Name, &w.Year, &id); err != nil {
			return nil, fmt.Errorf("store: pictures of source %d: %w", sourceID, err)
		}
		w.TMDBID = max(0, id.Int64)
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: pictures of source %d: %w", sourceID, err)
	}
	return out, nil
}

// SetPictureFill gives a title TMDB's poster, and its wide picture, in
// place of its source's.
func (s *Store) SetPictureFill(ctx context.Context, titleID int64, poster, backdrop string) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE titles SET poster_fill = ?, backdrop_fill = ? WHERE id = ?`,
			poster, backdrop, titleID); err != nil {
			return err
		}
		return settlePosters(ctx, tx, settleTitleSQL, titleID)
	})
	if err != nil {
		return fmt.Errorf("store: pictures of title %d: %w", titleID, err)
	}
	return nil
}

// PictureFailed records that a source's poster of a title did not load:
// its server said that it is not there, or it is no image (D143). The titles
// that it is the poster of then show another. It records nothing for an
// address that is no title's.
func (s *Store) PictureFailed(ctx context.Context, sourceID int64, address string, at time.Time) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO picture_checks (source_id, address, checked_at)
			SELECT ?1, ?2, ?3 WHERE EXISTS (`+titlesOfPosterSQL+`)
			ON CONFLICT (source_id, address) DO NOTHING`, sourceID, address, formatTime(at))
		if err != nil {
			return err
		}
		if n, err := rowsAffected(res); err != nil || n == 0 {
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE picture_checks SET checked_at = ? WHERE source_id = ? AND address = ?`,
					formatTime(at), sourceID, address)
			}
			return err
		}
		// A title whose details name another has that one instead.
		var others []int64
		rows, err := tx.QueryContext(ctx, `
			UPDATE titles AS t SET poster_found = json_extract(t.details, '$.other_poster')
			WHERE t.source_id = ?1 AND t.kind IN ('`+KindMovie+`', '`+KindSeries+`') AND t.poster_found = ?2 AND t.poster_found <> ''
				AND json_type(t.details, '$.other_poster') = 'text' AND NOT EXISTS (SELECT 1 FROM picture_checks pc
					WHERE pc.source_id = t.source_id AND pc.address = json_extract(t.details, '$.other_poster'))
			RETURNING id`, sourceID, address)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			others = append(others, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range others {
			if err := settlePosters(ctx, tx, settleTitleSQL, id); err != nil {
				return err
			}
		}
		return settlePosters(ctx, tx, settleAddressSQL, sourceID, address)
	})
	if err != nil {
		return fmt.Errorf("store: a picture's check: %w", err)
	}
	return nil
}

// PictureLoads records that a source's poster of a title loads, and the
// titles that it is the poster of show it again, unless they share it with
// many others.
func (s *Store) PictureLoads(ctx context.Context, sourceID int64, address string) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM picture_checks WHERE source_id = ? AND address = ?`, sourceID, address)
		if err != nil {
			return err
		}
		if n, err := rowsAffected(res); err != nil || n == 0 {
			return err
		}
		return settlePosters(ctx, tx, settleAddressSQL, sourceID, address)
	})
	if err != nil {
		return fmt.Errorf("store: a picture's check: %w", err)
	}
	return nil
}

// PictureFetch is a source's picture of a title to fetch again, with what
// fetching it needs.
type PictureFetch struct {
	SourceID   int64
	Address    string
	UserAgent  string
	PublicOnly bool
}

// PicturesToCheck returns up to limit of the sources' pictures recorded as
// not loading before a time, of enabled sources, to fetch again.
func (s *Store) PicturesToCheck(ctx context.Context, before time.Time, limit int) ([]PictureFetch, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT pc.source_id, pc.address, src.user_agent, src.public_only
		FROM picture_checks pc JOIN sources src ON src.id = pc.source_id
		WHERE pc.checked_at < ? AND src.enabled = 1 ORDER BY pc.checked_at LIMIT ?`, formatTime(before), limit)
	if err != nil {
		return nil, fmt.Errorf("store: pictures to check: %w", err)
	}
	defer rows.Close()
	var out []PictureFetch
	for rows.Next() {
		var f PictureFetch
		if err := rows.Scan(&f.SourceID, &f.Address, &f.UserAgent, &f.PublicOnly); err != nil {
			return nil, fmt.Errorf("store: pictures to check: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ForgetPictureChecks forgets the pictures recorded as not loading that are
// no title's poster any more.
func (s *Store) ForgetPictureChecks(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM picture_checks AS pc
		WHERE NOT EXISTS (SELECT 1 FROM titles t WHERE t.source_id = pc.source_id
				AND t.kind IN ('`+KindMovie+`', '`+KindSeries+`') AND t.poster = pc.address)
			AND NOT EXISTS (SELECT 1 FROM titles t WHERE t.source_id = pc.source_id
				AND t.kind IN ('`+KindMovie+`', '`+KindSeries+`') AND t.poster_found = pc.address AND t.poster_found <> '')`); err != nil {
		return fmt.Errorf("store: pictures' checks: %w", err)
	}
	return nil
}

// PictureCounts counts the titles that show TMDB's posters, and the
// sources' pictures recorded as not loading.
func (s *Store) PictureCounts(ctx context.Context) (filled, failing int, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM titles WHERE poster_fill <> '' AND poster_shown = poster_fill), (SELECT count(*) FROM picture_checks)`).Scan(&filled, &failing)
	if err != nil {
		return 0, 0, fmt.Errorf("store: count TMDB's pictures: %w", err)
	}
	return filled, failing, nil
}

// pictureAddressesSQL gives the address of every picture that something
// kept names, once for each that names it: channels' logos and their
// guides' icons, logos given by hand or by a rule, the icons of guides'
// channels, the logo packs' pictures that channels use, the logos of
// channels of the household's own, and the pictures of titles, from their sources, their details and TMDB, and of
// episodes. Channels and titles that their sources no longer list count,
// since they may come back.
const pictureAddressesSQL = `
	SELECT address FROM (
		SELECT logo AS address FROM channels
		UNION ALL SELECT guide_icon FROM channels
		UNION ALL SELECT logo FROM lineup_entries
		UNION ALL SELECT rule_logo FROM lineup_entries
		UNION ALL SELECT icon FROM guide_channels
		UNION ALL SELECT address FROM channel_logo_matches
		UNION ALL SELECT logo FROM own_channels
		UNION ALL SELECT poster FROM titles
		UNION ALL SELECT poster_found FROM titles
		UNION ALL SELECT poster_fill FROM titles
		UNION ALL SELECT backdrop_fill FROM titles
		UNION ALL SELECT json_extract(summary, '$.backdrop') FROM titles
		UNION ALL SELECT json_extract(details, '$.backdrop') FROM titles
		UNION ALL SELECT picture FROM episodes
	) WHERE typeof(address) = 'text' AND address <> ''`

// PictureAddresses calls yield with the address of every picture that a
// channel, a guide, a title or an episode names, so that the pictures
// that nothing names can be let go. An address may come more than once.
func (s *Store) PictureAddresses(ctx context.Context, yield func(address string)) error {
	rows, err := s.db.QueryContext(ctx, pictureAddressesSQL)
	if err != nil {
		return fmt.Errorf("store: pictures' addresses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return fmt.Errorf("store: pictures' addresses: %w", err)
		}
		yield(address)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: pictures' addresses: %w", err)
	}
	return nil
}
