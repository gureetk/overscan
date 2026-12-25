// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/source"
)

// Pictures of logo packs, and those that the administrator chose by hand
// (D185) for a channel in a lineup (lineup_entries.logo) or for a channel of
// the household's own (own_channels.logo). A choice is the picture's
// address, as a match is.

// packScheme starts the address of a picture in a pack. No source or guide
// can give such an address: theirs are http or https.
const packScheme = "pack:"

// PackPicture is a picture in a logo pack.
type PackPicture struct {
	PackID int64
	CRC    uint32 // of its content
	Path   string // where the pack holds it
}

// Address names the picture as the logos' order, the checks and the picture
// cache name any other. It changes when the picture does.
func (p PackPicture) Address() string {
	return fmt.Sprintf("%s%d/%08x/%s", packScheme, p.PackID, p.CRC, p.Path)
}

// IsPackPicture reports whether an address names a picture in a pack.
func IsPackPicture(address string) bool { return strings.HasPrefix(address, packScheme) }

// ParsePackPicture returns the picture that an address names.
func ParsePackPicture(address string) (PackPicture, bool) {
	rest, ok := strings.CutPrefix(address, packScheme)
	if !ok {
		return PackPicture{}, false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) != 3 || len(parts[1]) != 8 || parts[2] == "" {
		return PackPicture{}, false
	}
	pack, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || pack <= 0 {
		return PackPicture{}, false
	}
	sum, err := strconv.ParseUint(parts[1], 16, 32)
	if err != nil {
		return PackPicture{}, false
	}
	return PackPicture{pack, uint32(sum), parts[2]}, true
}

// packIDSQL is the ID of the pack that an address names a picture of, NULL
// for any other address.
func packIDSQL(address string) string {
	return `(CASE WHEN ` + address + ` GLOB '` + packScheme + `*' THEN CAST(substr(` + address + `, ` +
		strconv.Itoa(len(packScheme)+1) + `) AS INTEGER) END)`
}

// PackPicks calls yield with each picture of a pack that was chosen by hand,
// by its address, and how many channels have it: a channel in each lineup,
// and each channel of the household's own.
func (s *Store) PackPicks(ctx context.Context, yield func(address string, channels int)) error {
	if err := packPicks(ctx, s.db, yield); err != nil {
		return fmt.Errorf("store: logos chosen from packs: %w", err)
	}
	return nil
}

func packPicks(ctx context.Context, q rowQuerier, yield func(address string, channels int)) error {
	return eachRow(ctx, q, `
		SELECT logo, count(*) FROM (
			SELECT logo FROM lineup_entries WHERE logo GLOB '`+packScheme+`*'
			UNION ALL SELECT logo FROM own_channels WHERE logo GLOB '`+packScheme+`*'
		) GROUP BY logo ORDER BY logo`, nil, func(rows *sql.Rows) error {
		var address string
		var n int
		if err := rows.Scan(&address, &n); err != nil {
			return err
		}
		yield(address, n)
		return nil
	})
}

// MovePackPicks gives the channels whose logos were chosen by hand from
// packs other addresses, by the ones that they have: the same picture's in a
// pack's new file, or "" to give a channel back the logo that it finds by
// itself.
func (s *Store) MovePackPicks(ctx context.Context, moved map[string]string, now time.Time) error {
	if len(moved) == 0 {
		return nil
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error { return s.movePackPicks(ctx, tx, moved, now) })
	if err != nil {
		return fmt.Errorf("store: logos chosen from packs: %w", err)
	}
	return nil
}

func (s *Store) movePackPicks(ctx context.Context, tx *sql.Tx, moved map[string]string, now time.Time) error {
	own := 0
	for from, to := range moved {
		if !IsPackPicture(from) {
			return fmt.Errorf("%q is not the address of a pack's picture", from)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE lineup_entries SET logo = NULLIF(?, '') WHERE logo = ?", to, from); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE own_channels SET logo = ? WHERE logo = ?", to, from)
		if err != nil {
			return err
		}
		n, err := rowsAffected(res)
		if err != nil {
			return err
		}
		own += n
	}
	if own == 0 {
		return nil
	}
	return s.applyOwnCatalog(ctx, tx, now)
}

// dropPackPicks gives the channels whose logos were chosen by hand from a
// pack back the logos that they find by themselves.
func (s *Store) dropPackPicks(ctx context.Context, tx *sql.Tx, id int64, now time.Time) error {
	gone := map[string]string{}
	err := packPicks(ctx, tx, func(address string, _ int) {
		if p, ok := ParsePackPicture(address); ok && p.PackID == id {
			gone[address] = ""
		}
	})
	if err != nil {
		return err
	}
	return s.movePackPicks(ctx, tx, gone, now)
}

// ShowWithoutLogo is the list of the channels that no logo is found for
// (D185). ShowByName, those whose logo a pack has by their names alone, and
// ShowByHand, those whose logo was set by hand, are named as the guides'
// lists are (D140).
const ShowWithoutLogo = "without"

// LogoChannel is a channel in a lineup, and where its logo comes from.
type LogoChannel struct {
	EntryID   int64
	ChannelID int64
	LineupID  int64
	Lineup    string
	Number    int // 0 for none
	Name      string
	Source    string
	OwnID     int64  // of a channel of the household's own, 0 for any other
	Lineups   int    // how many lineups have it
	Listed    int    // how many lineups it is on the list for, 0 for one asked for on its own
	Logo      string // what devices see a copy of, "" for none
	ByHand    *string
	// Placeholder says that Logo is one that many of its source's channels
	// share, and that nothing else has one for it.
	Placeholder bool
	PackID      int64  // the pack that Logo is of, 0 for none
	Pack        string // its name
	// Match is what a pack's pictures are matched with.
	Match LogoCandidate
}

// logoChannelSQL selects the channels of lineups with where their logos come
// from, to be filtered by logoChannelFilter.
const logoChannelSQL = `
	SELECT e.id AS entry_id, c.id AS channel_id, e.lineup_id, l.name AS lineup, COALESCE(e.number, 0) AS number,
		` + entryName + ` AS name, s.name AS source, CASE WHEN s.type = '` + source.TypeOwn + `' THEN c.identity_key ELSE '' END AS own_key,
		` + entryLogo + ` AS logo, e.logo AS by_hand, e.rule_logo IS NOT NULL AS by_rule, ` + sharedLogoSQL + ` AS shared,
		c.logo AS own, pm.address AS matched, pm.how AS how, c.name AS source_name, COALESCE(k.name, '') AS category,
		c.xmltv_id AS xmltv_id, COALESCE(gc.xmltv_id, '') AS guide_id, COALESCE(gc.names, '') AS guide_names` + lineupEntryJoins + `
		JOIN lineups l ON l.id = e.lineup_id
		LEFT JOIN channel_logo_matches pm ON pm.channel_id = c.id
		LEFT JOIN channel_guide_matches gm ON gm.channel_id = c.id
		LEFT JOIN guide_channels gc ON gc.id = gm.guide_channel_id`

// placeholderSQL is true of a row of logoChannelSQL whose logo is one that
// many channels share.
const placeholderSQL = `(shared AND logo = own AND by_hand IS NULL AND NOT by_rule)`

// logoChannelFilter returns the condition on the rows of logoChannelSQL for
// a list.
func logoChannelFilter(show string) (string, bool) {
	switch show {
	case ShowAll:
		return "1", true
	case ShowWithoutLogo:
		// None at all chosen by hand is no logo missing.
		return `(logo = '' AND by_hand IS NULL OR ` + placeholderSQL + `)`, true
	case ShowByName:
		return `(logo = matched AND how = '` + LogoByNameAlone + `' AND by_hand IS NULL)`, true
	case ShowByHand:
		return `by_hand IS NOT NULL`, true
	}
	return "", false
}

// logoListedOnce returns what a list has one row for, "" if it has one for a
// channel in each lineup. A channel that lacks a logo mostly lacks it in
// each, and the choice of one is for all of them, as SetChannelLogo makes
// it.
func logoListedOnce(show string) string {
	switch show {
	case ShowWithoutLogo, ShowByName:
		return "channel_id"
	case ShowByHand:
		return "channel_id, by_hand"
	}
	return ""
}

// LogoChannels returns a page of the channels that devices see in a lineup,
// by where their logos come from: ShowAll, ShowWithoutLogo, ShowByName or
// ShowByHand. find, unless "", is a part of their names. On ShowAll, a
// channel comes once for each lineup that shows it; on the others once for
// all of them, as it is in the first, or on ShowByHand once for each logo
// that it was given. It returns how many the list has too.
func (s *Store) LogoChannels(ctx context.Context, show, find string, offset, limit int) ([]LogoChannel, int, error) {
	fail := func(err error) ([]LogoChannel, int, error) {
		return nil, 0, fmt.Errorf("store: channels' logos: %w", err)
	}
	cond, ok := logoChannelFilter(show)
	if !ok {
		return fail(fmt.Errorf("no such list %q", show))
	}
	var args []any
	if find = strings.TrimSpace(find); find != "" {
		cond += ` AND fold_name(name) LIKE ? ESCAPE '\'`
		args = append(args, likeText(find))
	}
	with := "WITH listed AS (" + logoChannelSQL + " WHERE " + shownEntry + "), page AS (SELECT *, "
	if once := logoListedOnce(show); once != "" {
		// Beside the least of a column, SQLite gives the others of its row.
		with += "count(*) AS on_list, min(lineup_id) FROM listed WHERE " + cond + " GROUP BY " + once + ") "
	} else {
		with += "1 AS on_list FROM listed WHERE " + cond + ") "
	}
	var total int
	if err := s.db.QueryRowContext(ctx, with+"SELECT count(*) FROM page", args...).Scan(&total); err != nil {
		return fail(err)
	}
	out, err := s.logoChannels(ctx, with, "ORDER BY lineup_id, number LIMIT ? OFFSET ?", append(args, max(limit, 0), max(offset, 0))...)
	if err != nil {
		return fail(err)
	}
	return out, total, nil
}

// LogoChannelCounts counts the channels on the lists of LogoChannels other
// than all.
func (s *Store) LogoChannelCounts(ctx context.Context) (map[string]int, error) {
	shows := []string{ShowWithoutLogo, ShowByName, ShowByHand}
	counts := make([]int, len(shows))
	var sums []string
	var into []any
	for i, show := range shows {
		cond, _ := logoChannelFilter(show)
		sums = append(sums, "(SELECT count(*) FROM (SELECT 1 FROM listed WHERE "+cond+" GROUP BY "+logoListedOnce(show)+"))")
		into = append(into, &counts[i])
	}
	err := s.db.QueryRowContext(ctx, "WITH listed AS ("+logoChannelSQL+" WHERE "+shownEntry+") SELECT "+
		strings.Join(sums, ", ")).Scan(into...)
	if err != nil {
		return nil, fmt.Errorf("store: channels' logos: %w", err)
	}
	out := map[string]int{}
	for i, show := range shows {
		out[show] = counts[i]
	}
	return out, nil
}

// LogoChannel returns a channel in a lineup by its entry's ID, whether
// devices see it or not, or ErrNotFound.
func (s *Store) LogoChannel(ctx context.Context, entryID int64) (LogoChannel, error) {
	out, err := s.logoChannels(ctx, "WITH page AS (SELECT *, 0 AS on_list FROM ("+logoChannelSQL+" WHERE e.id = ?)) ", "", entryID)
	if err != nil {
		return LogoChannel{}, fmt.Errorf("store: lineup entry %d's logo: %w", entryID, err)
	}
	if len(out) == 0 {
		return LogoChannel{}, ErrNotFound
	}
	return out[0], nil
}

// logoChannels reads the rows of logoChannelSQL, which with names page,
// with how many lineups each is on the list for.
func (s *Store) logoChannels(ctx context.Context, with, where string, args ...any) ([]LogoChannel, error) {
	var out []LogoChannel
	err := eachRow(ctx, s.db, with+`
		SELECT entry_id, channel_id, lineup_id, lineup, number, name, source, own_key, logo, by_hand,
			COALESCE(`+placeholderSQL+`, 0), COALESCE(`+packIDSQL("logo")+`, 0),
			COALESCE((SELECT lp.name FROM logo_packs lp WHERE lp.id = `+packIDSQL("page.logo")+`), ''),
			(SELECT count(*) FROM lineup_entries oe WHERE oe.channel_id = page.channel_id), on_list,
			source_name, category, xmltv_id, guide_id, guide_names
		FROM page `+where, args, func(rows *sql.Rows) error {
		var c LogoChannel
		var byHand sql.NullString
		var own, names string
		if err := rows.Scan(&c.EntryID, &c.ChannelID, &c.LineupID, &c.Lineup, &c.Number, &c.Name, &c.Source, &own, &c.Logo,
			&byHand, &c.Placeholder, &c.PackID, &c.Pack, &c.Lineups, &c.Listed, &c.Match.Name, &c.Match.Category, &c.Match.XMLTVID,
			&c.Match.GuideID, &names); err != nil {
			return err
		}
		c.Match.ID = c.ChannelID
		c.OwnID, _ = OwnChannelID(own)
		if byHand.Valid {
			c.ByHand = &byHand.String
		}
		if names != "" {
			c.Match.GuideNames = strings.Split(names, "\n")
		}
		out = append(out, c)
		return nil
	})
	return out, err
}

// SetChannelLogo sets the logo of an entry's channel by hand, as
// SetEntryLogo does, in the entry's lineup and in every other that has the
// channel, but for those where another logo was set by hand than the
// entry's. It returns how many lineups it set it in.
func (s *Store) SetChannelLogo(ctx context.Context, entryID int64, logo *string) (int, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE lineup_entries SET logo = ?1 WHERE channel_id = (SELECT channel_id FROM lineup_entries WHERE id = ?2)
			AND (logo IS NULL OR logo = (SELECT logo FROM lineup_entries WHERE id = ?2))`, logo, entryID)
	if err != nil {
		return 0, fmt.Errorf("store: lineup entry %d's logo: %w", entryID, err)
	}
	n, err := rowsAffected(res)
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return n, err
}
