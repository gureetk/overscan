// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"

	"overscan.gureet.ca/internal/source"
)

// Logo packs (D178): ZIP files of channels' logos that the administrator
// uploads. The packs' files are kept outside the database, in the data
// directory; the store knows them by their names there, and keeps which
// picture of which pack each channel uses. The logopack package works that
// out.

var (
	// ErrPackExists is returned for a pack named as another is.
	ErrPackExists = errors.New("store: a logo pack has that name")
	// ErrTooManyPacks is returned when a server has MaxLogoPacks already.
	ErrTooManyPacks = errors.New("store: the server has as many logo packs as it can keep")
	// ErrPackName is returned for a pack's name that cannot be used.
	ErrPackName = errors.New("store: not a name for a logo pack")
)

const (
	// MaxLogoPacks is how many logo packs a server keeps.
	MaxLogoPacks = 10
	// MaxPackName is how many characters a pack's name has at most.
	MaxPackName = 60
)

// The ways a channel finds its logo in a pack.
const (
	LogoByID        = "id"         // the picture is named after its guide's ID
	LogoByName      = "name"       // its name and its country
	LogoByNameAlone = "name_alone" // its name, with no country to check it by
)

// The logos that can come first (D178), before the others in their order.
const (
	LogosFromSource = "provider" // the source's, then the guide's, then a pack's
	LogosFromGuide  = "guide"    // the guide's, then the source's, then a pack's
	LogosFromPack   = "pack"     // a pack's, then the source's and the guide's
)

// settingLogoSource says which logos come first; LogosFromSource until set.
const settingLogoSource = "logo_source"

// ValidLogoSource reports whether logos can come first from a source.
func ValidLogoSource(v string) bool {
	return v == LogosFromSource || v == LogosFromGuide || v == LogosFromPack
}

// LogoSource returns which logos come first.
func (s *Store) LogoSource(ctx context.Context) (string, error) {
	v, _, err := s.setting(ctx, settingLogoSource)
	if err != nil {
		return "", fmt.Errorf("store: which logos come first: %w", err)
	}
	if !ValidLogoSource(v) {
		v = LogosFromSource
	}
	return v, nil
}

// SetLogoSource sets which logos come first.
func (s *Store) SetLogoSource(ctx context.Context, v string) error {
	if !ValidLogoSource(v) {
		return fmt.Errorf("store: logos cannot come first from %q", v)
	}
	if err := s.setSetting(ctx, settingLogoSource, v); err != nil {
		return fmt.Errorf("store: which logos come first: %w", err)
	}
	return nil
}

// LogoPackFile is a pack's file, and what it holds.
type LogoPackFile struct {
	File                         string // in the folder of packs: its own folder, a slash, and its name there
	Bytes                        int64
	Pictures, SVG, Large, Unread int
	Countries                    map[string]int // how many of its pictures are of each country
}

// PackCountry is a country that a pack has logos of.
type PackCountry struct {
	Code     string
	Pictures int
	Ticked   bool // a channel that shows no country can take them by its name alone
	Fits     int  // the channels that would then find a logo there
}

// LogoPack is a logo pack.
type LogoPack struct {
	ID   int64
	Name string
	LogoPackFile
	Enabled    bool
	Position   int // from 1
	AddedAt    time.Time
	ReplacedAt time.Time // zero if its file is the first
	// ByID, ByName and ByNameAlone count the channels that found a logo in
	// it, by how.
	ByID, ByName, ByNameAlone int
	// Picks counts the channels whose logo was chosen by hand from it: a
	// channel in each lineup, and each of the household's own.
	Picks  int
	Places []PackCountry // by code
}

// Matched counts the channels that found a logo in the pack.
func (p LogoPack) Matched() int { return p.ByID + p.ByName + p.ByNameAlone }

// CheckPackName returns a pack's name without the spaces around it, and
// ErrPackName for one that cannot be used.
func CheckPackName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxPackName || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrPackName
	}
	return name, nil
}

// LogoPacks returns the logo packs, in their order.
func (s *Store) LogoPacks(ctx context.Context) ([]LogoPack, error) {
	return s.logoPacks(ctx, "")
}

// LogoPack returns a logo pack, or ErrNotFound.
func (s *Store) LogoPack(ctx context.Context, id int64) (LogoPack, error) {
	packs, err := s.logoPacks(ctx, " WHERE p.id = ?", id)
	if err == nil && len(packs) == 0 {
		return LogoPack{}, ErrNotFound
	}
	if err != nil {
		return LogoPack{}, err
	}
	return packs[0], nil
}

// LogoPackPath returns a pack's name, and where its file is in the folder
// of packs, or ErrNotFound.
func (s *Store) LogoPackPath(ctx context.Context, id int64) (name, file string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT name, file FROM logo_packs WHERE id = ?", id).Scan(&name, &file)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("store: logo pack %d: %w", id, err)
	}
	return name, file, nil
}

func (s *Store) logoPacks(ctx context.Context, where string, args ...any) ([]LogoPack, error) {
	var out []LogoPack
	at := map[int64]int{}
	fail := func(err error) ([]LogoPack, error) { return nil, fmt.Errorf("store: logo packs: %w", err) }
	err := eachRow(ctx, s.db, `
		SELECT p.id, p.name, p.file, p.bytes, p.pictures, p.svg, p.large, p.unread, p.enabled, p.position, p.added_at, p.replaced_at,
			(SELECT count(*) FROM channel_logo_matches m WHERE m.pack_id = p.id AND m.how = '`+LogoByID+`'),
			(SELECT count(*) FROM channel_logo_matches m WHERE m.pack_id = p.id AND m.how = '`+LogoByName+`'),
			(SELECT count(*) FROM channel_logo_matches m WHERE m.pack_id = p.id AND m.how = '`+LogoByNameAlone+`')
		FROM logo_packs p`+where+` ORDER BY p.position, p.id`, args, func(rows *sql.Rows) error {
		var p LogoPack
		var added string
		var replaced sql.NullString
		err := rows.Scan(&p.ID, &p.Name, &p.File, &p.Bytes, &p.Pictures, &p.SVG, &p.Large, &p.Unread, &p.Enabled, &p.Position,
			&added, &replaced, &p.ByID, &p.ByName, &p.ByNameAlone)
		if err == nil {
			p.AddedAt, err = parseTime(added)
		}
		if err == nil && replaced.Valid {
			p.ReplacedAt, err = parseTime(replaced.String)
		}
		p.Countries = map[string]int{}
		at[p.ID] = len(out)
		out = append(out, p)
		return err
	})
	if err != nil {
		return fail(err)
	}
	err = eachRow(ctx, s.db, `
		SELECT pack_id, country, pictures, ticked, fits FROM logo_pack_countries WHERE pictures > 0 ORDER BY pack_id, country`, nil,
		func(rows *sql.Rows) error {
			var id int64
			var c PackCountry
			if err := rows.Scan(&id, &c.Code, &c.Pictures, &c.Ticked, &c.Fits); err != nil {
				return err
			}
			if i, ok := at[id]; ok {
				out[i].Places = append(out[i].Places, c)
				out[i].Countries[c.Code] = c.Pictures
			}
			return nil
		})
	if err != nil {
		return fail(err)
	}
	err = packPicks(ctx, s.db, func(address string, channels int) {
		if pic, ok := ParsePackPicture(address); ok {
			if i, ok := at[pic.PackID]; ok {
				out[i].Picks += channels
			}
		}
	})
	if err != nil {
		return fail(err)
	}
	return out, nil
}

// AddLogoPack adds a pack after the others, turned on, and returns its ID.
// A name that another pack has gives ErrPackExists, and a server that keeps
// MaxLogoPacks already gives ErrTooManyPacks.
func (s *Store) AddLogoPack(ctx context.Context, name string, f LogoPackFile, now time.Time) (int64, error) {
	name, err := CheckPackName(name)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM logo_packs").Scan(&n); err != nil {
			return err
		}
		if n >= MaxLogoPacks {
			return ErrTooManyPacks
		}
		err := tx.QueryRowContext(ctx, `
			INSERT INTO logo_packs (name, file, bytes, pictures, svg, large, unread, position, added_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, (SELECT COALESCE(max(position), 0) + 1 FROM logo_packs), ?) RETURNING id`,
			name, f.File, f.Bytes, f.Pictures, f.SVG, f.Large, f.Unread, formatTime(now)).Scan(&id)
		if errors.Is(err, sqlite3.CONSTRAINT_UNIQUE) {
			return ErrPackExists
		}
		if err != nil {
			return err
		}
		return setPackCountries(ctx, tx, id, f.Countries)
	})
	if errors.Is(err, ErrPackExists) || errors.Is(err, ErrTooManyPacks) {
		return 0, err
	}
	if err != nil {
		return 0, fmt.Errorf("store: add a logo pack: %w", err)
	}
	return id, nil
}

// ReplaceLogoPack gives a pack another file. The countries ticked for it
// stay ticked. The next match gives the logos chosen by hand from it their
// addresses in the new file (MovePackPicks).
func (s *Store) ReplaceLogoPack(ctx context.Context, id int64, f LogoPackFile, now time.Time) error {
	return s.changePack(ctx, id, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE logo_packs SET file = ?, bytes = ?, pictures = ?, svg = ?, large = ?, unread = ?, replaced_at = ? WHERE id = ?`,
			f.File, f.Bytes, f.Pictures, f.SVG, f.Large, f.Unread, formatTime(now), id)
		if err == nil {
			err = mustAffect(res)
		}
		if err != nil {
			return err
		}
		return setPackCountries(ctx, tx, id, f.Countries)
	})
}

// setPackCountries records how many pictures a pack has of each country.
func setPackCountries(ctx context.Context, tx *sql.Tx, id int64, countries map[string]int) error {
	if _, err := tx.ExecContext(ctx, "UPDATE logo_pack_countries SET pictures = 0, fits = 0 WHERE pack_id = ?", id); err != nil {
		return err
	}
	for code, n := range countries {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO logo_pack_countries (pack_id, country, pictures) VALUES (?, ?, ?)
			ON CONFLICT (pack_id, country) DO UPDATE SET pictures = excluded.pictures`, id, code, n); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM logo_pack_countries WHERE pack_id = ? AND pictures = 0 AND ticked = 0", id)
	return err
}

// changePack runs fn on a pack in a transaction.
func (s *Store) changePack(ctx context.Context, id int64, fn func(tx *sql.Tx) error) error {
	err := s.inTx(ctx, fn)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrPackExists) {
		return err
	}
	if err != nil {
		return fmt.Errorf("store: logo pack %d: %w", id, err)
	}
	return nil
}

// RenameLogoPack gives a pack another name.
func (s *Store) RenameLogoPack(ctx context.Context, id int64, name string) error {
	name, err := CheckPackName(name)
	if err != nil {
		return err
	}
	return s.changePack(ctx, id, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE logo_packs SET name = ? WHERE id = ?", name, id)
		if errors.Is(err, sqlite3.CONSTRAINT_UNIQUE) {
			return ErrPackExists
		}
		if err != nil {
			return err
		}
		return mustAffect(res)
	})
}

// SetLogoPackEnabled turns a pack on or off. Off, no channel shows its
// logos from then on, and the channels take another pack's when they are
// matched again.
func (s *Store) SetLogoPackEnabled(ctx context.Context, id int64, on bool) error {
	return s.changePack(ctx, id, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE logo_packs SET enabled = ? WHERE id = ?", on, id)
		if err != nil {
			return err
		}
		return mustAffect(res)
	})
}

// TickPackCountries sets the countries, by their codes, whose logos in a
// pack a channel that shows no country can take by its name alone.
func (s *Store) TickPackCountries(ctx context.Context, id int64, codes []string) error {
	return s.changePack(ctx, id, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM logo_packs WHERE id = ?", id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, "UPDATE logo_pack_countries SET ticked = 0 WHERE pack_id = ?", id); err != nil {
			return err
		}
		for _, code := range codes {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO logo_pack_countries (pack_id, country, ticked) VALUES (?, ?, 1)
				ON CONFLICT (pack_id, country) DO UPDATE SET ticked = 1`, id, code); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM logo_pack_countries WHERE pack_id = ? AND pictures = 0 AND ticked = 0", id)
		return err
	})
}

// MoveLogoPack puts a pack at a position, from 1, moving the others along.
// A position past the last puts it last.
func (s *Store) MoveLogoPack(ctx context.Context, id int64, position int) error {
	return s.changePack(ctx, id, func(tx *sql.Tx) error {
		ids, err := packOrder(ctx, tx)
		if err != nil {
			return err
		}
		at := -1
		for i, p := range ids {
			if p == id {
				at = i
			}
		}
		if at < 0 {
			return ErrNotFound
		}
		ids = append(ids[:at], ids[at+1:]...)
		to := min(max(position, 1), len(ids)+1) - 1
		ids = append(ids[:to], append([]int64{id}, ids[to:]...)...)
		return setPackOrder(ctx, tx, ids)
	})
}

// DeleteLogoPack removes a pack, whose logos no channel shows from then on.
// The channels whose logo was chosen by hand from it find theirs by
// themselves again. The packs after it move up. Its file is the caller's to
// remove.
func (s *Store) DeleteLogoPack(ctx context.Context, id int64, now time.Time) error {
	return s.changePack(ctx, id, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM logo_packs WHERE id = ?", id)
		if err == nil {
			err = mustAffect(res)
		}
		if err == nil {
			err = s.dropPackPicks(ctx, tx, id, now)
		}
		if err != nil {
			return err
		}
		ids, err := packOrder(ctx, tx)
		if err != nil {
			return err
		}
		return setPackOrder(ctx, tx, ids)
	})
}

func packOrder(ctx context.Context, tx *sql.Tx) ([]int64, error) {
	var ids []int64
	err := eachRow(ctx, tx, "SELECT id FROM logo_packs ORDER BY position, id", nil, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		ids = append(ids, id)
		return err
	})
	return ids, err
}

func setPackOrder(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, "UPDATE logo_packs SET position = ? WHERE id = ? AND position <> ?", i+1, id, i+1); err != nil {
			return err
		}
	}
	return nil
}

// LogoCandidate is a channel that can take its logo from a pack, and what a
// pack's pictures are matched with.
type LogoCandidate struct {
	ID       int64
	Name     string // as its source gives it
	Category string // its category's name at its source, "" if none
	XMLTVID  string // its guide's ID, as its source gives it
	// GuideID and GuideNames are the ID and the names of the channel of a
	// guide of the household's own that fills it (D139, D140), if one does.
	GuideID    string
	GuideNames []string
}

// LogoCandidates calls yield with each channel that can take its logo from
// a pack: every channel that a source still lists, but for the household's
// own, whose logos are chosen by hand (D157).
func (s *Store) LogoCandidates(ctx context.Context, yield func(LogoCandidate)) error {
	err := eachRow(ctx, s.db, `
		SELECT c.id, c.name, COALESCE(k.name, ''), c.xmltv_id, COALESCE(gc.xmltv_id, ''), COALESCE(gc.names, '')
		FROM channels c JOIN sources s ON s.id = c.source_id LEFT JOIN categories k ON k.id = c.category_id
			LEFT JOIN channel_guide_matches gm ON gm.channel_id = c.id
			LEFT JOIN guide_channels gc ON gc.id = gm.guide_channel_id
		WHERE c.missing_since IS NULL AND c.moved_to IS NULL AND s.type <> '`+source.TypeOwn+`'
		ORDER BY c.id`, nil, func(rows *sql.Rows) error {
		var c LogoCandidate
		var names string
		if err := rows.Scan(&c.ID, &c.Name, &c.Category, &c.XMLTVID, &c.GuideID, &names); err != nil {
			return err
		}
		if names != "" {
			c.GuideNames = strings.Split(names, "\n")
		}
		yield(c)
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: channels for logo packs: %w", err)
	}
	return nil
}

// LogoMatch is the picture that a pack has for a channel.
type LogoMatch struct {
	ChannelID int64
	PackID    int64
	Address   string // of the picture (PackPicture.Address)
	How       string // LogoByID, LogoByName or LogoByNameAlone
}

// SetLogoMatches makes matches every channel's picture in a pack, changing
// only what differs, and fits, by pack and country, the counts of the
// channels that would find one in a country that is not ticked. It reports
// whether a channel's picture changed.
func (s *Store) SetLogoMatches(ctx context.Context, matches []LogoMatch, fits map[int64]map[string]int) (bool, error) {
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := map[int64]LogoMatch{}
		err := eachRow(ctx, tx, "SELECT channel_id, pack_id, address, how FROM channel_logo_matches", nil, func(rows *sql.Rows) error {
			var m LogoMatch
			err := rows.Scan(&m.ChannelID, &m.PackID, &m.Address, &m.How)
			now[m.ChannelID] = m
			return err
		})
		if err != nil {
			return err
		}
		for _, m := range matches {
			was, ok := now[m.ChannelID]
			delete(now, m.ChannelID)
			if ok && was == m {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO channel_logo_matches (channel_id, pack_id, address, how) VALUES (?, ?, ?, ?)
				ON CONFLICT (channel_id) DO UPDATE SET pack_id = excluded.pack_id, address = excluded.address, how = excluded.how`,
				m.ChannelID, m.PackID, m.Address, m.How); err != nil {
				return err
			}
			changed = true
		}
		for id := range now { // those without a match any more
			if _, err := tx.ExecContext(ctx, "DELETE FROM channel_logo_matches WHERE channel_id = ?", id); err != nil {
				return err
			}
			changed = true
		}
		if _, err := tx.ExecContext(ctx, "UPDATE logo_pack_countries SET fits = 0 WHERE fits <> 0"); err != nil {
			return err
		}
		for pack, countries := range fits {
			for code, n := range countries {
				if _, err := tx.ExecContext(ctx, "UPDATE logo_pack_countries SET fits = ? WHERE pack_id = ? AND country = ?",
					n, pack, code); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store: channels' logos from packs: %w", err)
	}
	return changed, nil
}

// LogoUse counts the channels that devices see in a lineup by where their
// logos come from: LogoFromSource, LogoFromGuide, LogoFromSourceGuide,
// LogoFromPack, LogoFromHand, LogoFromRule, or LogoFromNothing for those
// that show their names; and, by its ID, those that show a logo of each
// pack.
type LogoUse struct {
	From map[string]int
	Pack map[int64]int
}

// LogoUse counts where the logos of the channels that devices see come
// from, a channel once for each lineup that shows it. The logos of the
// household's own channels were set by hand.
func (s *Store) LogoUse(ctx context.Context) (LogoUse, error) {
	use := LogoUse{From: map[string]int{}, Pack: map[int64]int{}}
	err := eachRow(ctx, s.db, `
		WITH shown AS (
			SELECT e.logo AS by_hand, e.rule_logo AS rule, c.logo AS own, c.id AS channel_id, s.type = '`+source.TypeOwn+`' AS household,
				`+entryLogo+` AS logo`+lineupEntryJoins+`
			WHERE `+shownEntry+`
		), placed AS (
			SELECT CASE WHEN logo = '' THEN '`+LogoFromNothing+`' WHEN by_hand IS NOT NULL OR household AND logo = own THEN '`+LogoFromHand+`'
					WHEN rule IS NOT NULL THEN '`+LogoFromRule+`' WHEN pm.address = logo THEN '`+LogoFromPack+`'
					WHEN logo = own THEN '`+LogoFromSource+`' ELSE '`+LogoFromGuide+`' END AS origin,
				`+packIDSQL("logo")+` AS pack_id
			FROM shown LEFT JOIN channel_logo_matches pm ON pm.channel_id = shown.channel_id
		)
		SELECT origin, COALESCE(pack_id, 0), count(*) FROM placed GROUP BY 1, 2`, nil, func(rows *sql.Rows) error {
		var from string
		var pack int64
		var n int
		if err := rows.Scan(&from, &pack, &n); err != nil {
			return err
		}
		use.From[from] += n
		if pack != 0 {
			use.Pack[pack] += n
		}
		return nil
	})
	if err != nil {
		return LogoUse{}, fmt.Errorf("store: where logos come from: %w", err)
	}
	return use, nil
}
