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

	"overscan.gureet.ca/internal/source"
)

// Channels of the household's own (D157, D158, D161). Each belongs to the
// built-in source, of type own, which Overscan makes with the first of
// them: its channels join the lineups as any source's do, and play what the
// administrator picked from the films and series of the library sources,
// in order, on a clock.

// OwnSourceName is the name that the built-in source takes, with a number
// after it where a source of the household's has that name.
const OwnSourceName = "overscan"

// OwnCategory is the category of the built-in source's channels, which
// the lineups' groups take as any source's.
const OwnCategory = "Own channels"

// OwnKeyPrefix starts the identity key of an own channel's channel in the
// catalog, and its stream's reference, before its ID.
const OwnKeyPrefix = "own:"

// Limits on own channels.
const (
	MaxOwnChannels = 100
	MaxOwnPicks    = 500
	MaxOwnName     = 80
	MaxOwnLogo     = 2048
	MaxOwnNumber   = 99999
	MaxOwnBlocks   = 20
)

// The orders in which a list plays (D163): as listed, shuffled with every
// item once before any comes again, or with its shows mixed, each show's
// episodes in their order.
const (
	OrderListed   = "listed"
	OrderShuffled = "shuffled"
	OrderMixed    = "mixed"
)

// ValidOrder reports whether o is one of the orders.
func ValidOrder(o string) bool { return o == OrderListed || o == OrderShuffled || o == OrderMixed }

// The kinds of pick.
const (
	PickShelf   = "shelf"   // a library category: every film or series on it
	PickSeries  = "series"  // a series: every episode
	PickSeason  = "season"  // a season of a series
	PickFilm    = "film"    // a film
	PickEpisode = "episode" // an episode
)

// The frame rates of own channels (D161), as the store keeps them.
const (
	OwnRate24 = "23.976"
	OwnRate25 = "25"
	OwnRate30 = "29.97"
)

// OwnChannel is a channel of the household's own.
type OwnChannel struct {
	ID       int64
	Name     string
	Logo     string // its logo's address, "" for none
	Number   int    // the number it would like, 0 for none
	Profile  string // the transcoding profile that makes its stream
	Rate     string // its frame rate: OwnRate24, OwnRate25 or OwnRate30
	Position int
	// CreatedAt is when it was made, and ChangedAt when what it plays last
	// changed.
	CreatedAt, ChangedAt time.Time
	// ChannelID is its channel in the catalog, which lineups hold; 0 if
	// none.
	ChannelID int64
	// Picks are what it plays, in order: in OwnChannel, not in OwnChannels,
	// which gives their number in PickCount. Order is the order in which
	// they play.
	Picks     []OwnPick
	PickCount int
	Order     string
	// Blocks are its blocks by time of day, by start: in OwnChannel, not in
	// OwnChannels (D163).
	Blocks []OwnBlock
}

// OwnBlock is a block of an own channel's week (D163): on its days, from
// the time it starts to the time it ends, the channel plays the block's
// list rather than its main list.
type OwnBlock struct {
	ID   int64
	Name string
	// Days has a bit for each day on which the block starts, Monday 1,
	// Tuesday 2 and so on to Sunday 64.
	Days int
	// Start and Stop are minutes after midnight on the server's clock; a
	// Stop before Start is the next day's.
	Start, Stop int
	// OnTime says that the block starts at its time, rather than once the
	// programme that plays then has ended.
	OnTime bool
	Order  string
	// Picks are what it plays, in order, in OwnChannel; PickCount their
	// number. Items are its films and episodes, in OwnLists.
	Picks     []OwnPick
	PickCount int
	Items     []OwnItem
}

// OwnPick is something that an own channel plays: a shelf, a series, a
// season, a film or an episode of a library source.
type OwnPick struct {
	Kind       string
	CategoryID int64 // a shelf's
	TitleID    int64 // a series', a season's or a film's
	Season     int   // a season's number
	EpisodeID  int64 // an episode's
	// Name and Source say what it is, as the admin shows it: the shelf's,
	// the film's or the series' name, or the episode's label, and its
	// source's name. Missing says that its source no longer lists it.
	Name    string
	Source  string
	Missing bool
}

// PickError is a pick that cannot be played. Its text says why.
type PickError struct{ Text string }

func (e *PickError) Error() string { return e.Text }

// ErrOwnLimit is the error for one own channel too many.
var ErrOwnLimit = errors.New("store: as many own channels as there may be")

// ownKey returns the identity key of an own channel's channel.
func ownKey(id int64) string { return OwnKeyPrefix + strconv.FormatInt(id, 10) }

// OwnChannelID returns the own channel whose stream's reference is ref, as
// the catalog keeps it.
func OwnChannelID(ref string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimPrefix(ref, OwnKeyPrefix), 10, 64)
	return n, err == nil && strings.HasPrefix(ref, OwnKeyPrefix) && n > 0
}

// OwnSource returns the built-in source's ID, and false if there is none.
func (s *Store) OwnSource(ctx context.Context) (int64, bool, error) {
	id, _, ok, err := s.OwnSourceNamed(ctx)
	return id, ok, err
}

// OwnSourceNamed returns the built-in source's ID and name, and false if
// there is none.
func (s *Store) OwnSourceNamed(ctx context.Context) (int64, string, bool, error) {
	var id int64
	var name string
	err := s.db.QueryRowContext(ctx, "SELECT id, name FROM sources WHERE type = ?", source.TypeOwn).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, fmt.Errorf("store: the built-in source: %w", err)
	}
	return id, name, true, nil
}

// ensureOwnSource returns the built-in source's ID, making it if there is
// none: named OwnSourceName, or with a number after it where a source has
// that name; numbered as its channels ask, with no limit of streams, since
// each of its channels' files counts against its own source.
func ensureOwnSource(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM sources WHERE type = ?", source.TypeOwn).Scan(&id)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	for n := 1; n < 100; n++ {
		name := OwnSourceName
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		err = tx.QueryRowContext(ctx, `
			INSERT INTO sources (name, type, host, enabled, max_connections, refresh_seconds, numbers)
			VALUES (?, ?, '', 1, 0, 86400, 'provider')
			ON CONFLICT (name) DO NOTHING
			RETURNING id`, name, source.TypeOwn).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	return 0, errors.New("no name is free for the built-in source")
}

const ownChannelColumns = `o.id, o.name, o.logo, o.number, o.profile, o.frame_rate, o.position, o.created_at, o.changed_at,
	COALESCE((SELECT c.id FROM channels c JOIN sources cs ON cs.id = c.source_id
		WHERE cs.type = '` + source.TypeOwn + `' AND c.identity_key = '` + OwnKeyPrefix + `' || o.id), 0),
	(SELECT count(*) FROM own_channel_picks p WHERE p.channel_id = o.id AND p.block = 0), o.play_order`

func scanOwnChannel(row rowScanner) (OwnChannel, error) {
	var c OwnChannel
	var created, changed string
	err := row.Scan(&c.ID, &c.Name, &c.Logo, &c.Number, &c.Profile, &c.Rate, &c.Position, &created, &changed,
		&c.ChannelID, &c.PickCount, &c.Order)
	if err == nil {
		c.CreatedAt, err = parseTime(created)
	}
	if err == nil {
		c.ChangedAt, err = parseTime(changed)
	}
	return c, err
}

// OwnChannels returns the household's channels, in their order.
func (s *Store) OwnChannels(ctx context.Context) ([]OwnChannel, error) {
	return ownChannels(ctx, s.db)
}

func ownChannels(ctx context.Context, q rowsQuerier) ([]OwnChannel, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+ownChannelColumns+" FROM own_channels o ORDER BY o.position, o.id")
	if err != nil {
		return nil, fmt.Errorf("store: own channels: %w", err)
	}
	defer rows.Close()
	out := []OwnChannel{}
	for rows.Next() {
		c, err := scanOwnChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("store: own channels: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: own channels: %w", err)
	}
	return out, nil
}

// OwnChannel returns an own channel with its picks, or ErrNotFound.
func (s *Store) OwnChannel(ctx context.Context, id int64) (OwnChannel, error) {
	c, err := scanOwnChannel(s.db.QueryRowContext(ctx, "SELECT "+ownChannelColumns+" FROM own_channels o WHERE o.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return OwnChannel{}, ErrNotFound
	}
	if err == nil {
		c.Picks, err = s.ownPicks(ctx, id, 0)
	}
	if err == nil {
		c.Blocks, err = s.ownBlocks(ctx, id)
	}
	for i := range c.Blocks {
		if err == nil {
			c.Blocks[i].Picks, err = s.ownPicks(ctx, id, c.Blocks[i].ID)
		}
	}
	if err != nil {
		return OwnChannel{}, fmt.Errorf("store: own channel %d: %w", id, err)
	}
	return c, nil
}

// ownPicks returns the picks of an own channel's list, its main list for
// block 0, in order, with what they are.
func (s *Store) ownPicks(ctx context.Context, id, block int64) ([]OwnPick, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.kind, COALESCE(p.category_id, 0), COALESCE(p.title_id, 0), COALESCE(p.season, 0), COALESCE(p.episode_id, 0),
			CASE p.kind
				WHEN 'shelf' THEN lc.name
				WHEN 'episode' THEN et.name || ' S' || e.season || ' E' || e.number
				ELSE t.name END,
			COALESCE(lcs.name, ts.name, ets.name, ''),
			CASE p.kind
				WHEN 'shelf' THEN 0
				WHEN 'episode' THEN e.missing_since IS NOT NULL OR et.missing_since IS NOT NULL
				ELSE t.missing_since IS NOT NULL END
		FROM own_channel_picks p
			LEFT JOIN library_categories lc ON lc.id = p.category_id LEFT JOIN sources lcs ON lcs.id = lc.source_id
			LEFT JOIN titles t ON t.id = p.title_id LEFT JOIN sources ts ON ts.id = t.source_id
			LEFT JOIN episodes e ON e.id = p.episode_id LEFT JOIN titles et ON et.id = e.title_id
			LEFT JOIN sources ets ON ets.id = et.source_id
		WHERE p.channel_id = ? AND p.block = ?
		ORDER BY p.position`, id, block)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OwnPick{}
	for rows.Next() {
		var p OwnPick
		var name sql.NullString
		if err := rows.Scan(&p.Kind, &p.CategoryID, &p.TitleID, &p.Season, &p.EpisodeID, &name, &p.Source, &p.Missing); err != nil {
			return nil, err
		}
		p.Name = name.String
		if p.Kind == PickSeason {
			p.Name += ", season " + strconv.Itoa(p.Season)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ownLogoFits reports whether an own channel's logo can have an address: one
// of the web, or that of a picture in a logo pack (D185).
func ownLogoFits(address string) bool {
	if _, ok := ParsePackPicture(address); ok {
		return len(address) <= MaxOwnLogo
	}
	return len(address) <= MaxOwnLogo && (strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://"))
}

// checkOwn checks what the administrator gives an own channel: a name of
// up to MaxOwnName characters, a logo's address that fits, a number, a frame rate, and a profile that this server knows and that
// transcodes, since a channel's stream is always made anew (D158).
func checkOwn(ctx context.Context, q querier, c OwnChannel) error {
	bad := func(text string) error { return &PickError{Text: text} }
	switch {
	case strings.TrimSpace(c.Name) == "" || len([]rune(c.Name)) > MaxOwnName:
		return bad(fmt.Sprintf("A channel's name is 1 to %d characters.", MaxOwnName))
	case c.Logo != "" && !ownLogoFits(c.Logo):
		return bad("A channel's logo is an http or https address, or one of a logo pack's, or none.")
	case c.Number < 0 || c.Number > MaxOwnNumber:
		return bad(fmt.Sprintf("A channel's number is 0 to %d, 0 for none.", MaxOwnNumber))
	case c.Rate != OwnRate24 && c.Rate != OwnRate25 && c.Rate != OwnRate30:
		return bad("A channel's frame rate is 23.976, 25 or 29.97.")
	}
	p, err := profileNamed(ctx, q, c.Profile)
	if errors.Is(err, ErrNoSuchProfile) || err == nil && !p.Transcodes() {
		return bad("Choose a profile that transcodes: a channel's stream is always made anew.")
	}
	return err
}

// AddOwnChannel makes an own channel, and the built-in source if it is the
// first, and joins its channel to the lineups. It returns its ID, a
// *PickError for a setting that breaks a rule, or ErrOwnLimit.
func (s *Store) AddOwnChannel(ctx context.Context, c OwnChannel, at time.Time) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkOwn(ctx, tx, c); err != nil {
			return err
		}
		var n, last int
		if err := tx.QueryRowContext(ctx, "SELECT count(*), COALESCE(max(position), 0) FROM own_channels").Scan(&n, &last); err != nil {
			return err
		}
		if n >= MaxOwnChannels {
			return ErrOwnLimit
		}
		if _, err := ensureOwnSource(ctx, tx); err != nil {
			return err
		}
		when := formatTime(at)
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO own_channels (name, logo, number, profile, frame_rate, position, created_at, changed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			strings.TrimSpace(c.Name), c.Logo, c.Number, c.Profile, c.Rate, last+1, when, when).Scan(&id); err != nil {
			return err
		}
		return s.applyOwnCatalog(ctx, tx, at)
	})
	if err != nil {
		var pe *PickError
		if errors.As(err, &pe) || errors.Is(err, ErrOwnLimit) {
			return 0, err
		}
		return 0, fmt.Errorf("store: add own channel: %w", err)
	}
	return id, nil
}

// ChangeOwnChannel changes an own channel's name, logo, number, profile and
// frame rate, and its channel in the catalog. A new profile or frame rate
// holds from the next time its stream starts.
func (s *Store) ChangeOwnChannel(ctx context.Context, c OwnChannel, at time.Time) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkOwn(ctx, tx, c); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE own_channels SET name = ?, logo = ?, number = ?, profile = ?, frame_rate = ? WHERE id = ?`,
			strings.TrimSpace(c.Name), c.Logo, c.Number, c.Profile, c.Rate, c.ID)
		if err == nil {
			err = mustAffect(res)
		}
		if err == nil {
			err = s.applyOwnCatalog(ctx, tx, at)
		}
		return err
	})
	var pe *PickError
	if err != nil && !errors.As(err, &pe) && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: change own channel %d: %w", c.ID, err)
	}
	return err
}

// RemoveOwnChannel removes an own channel with its picks and its schedule;
// its channel leaves the lineups as a channel that its source stopped
// listing does.
func (s *Store) RemoveOwnChannel(ctx context.Context, id int64, at time.Time) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM own_channels WHERE id = ?", id)
		if err == nil {
			err = mustAffect(res)
		}
		if err == nil {
			err = s.applyOwnCatalog(ctx, tx, at)
		}
		return err
	})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: remove own channel %d: %w", id, err)
	}
	return err
}

// applyOwnCatalog makes the built-in source's catalog match the own
// channels, as a refresh of a source does (ApplyCatalog): new ones join
// every lineup, under the number they would like where it is free, and
// removed ones go as missing channels do. It is part of the transaction that
// changes the own channels, so that no failure leaves the one without the
// other. Without a built-in source, it does nothing.
func (s *Store) applyOwnCatalog(ctx context.Context, tx *sql.Tx, at time.Time) error {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM sources WHERE type = ?", source.TypeOwn).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	list, err := ownChannels(ctx, tx)
	if err != nil {
		return err
	}
	channels := make([]CatalogChannel, len(list))
	for i, c := range list {
		channels[i] = CatalogChannel{IdentityKey: ownKey(c.ID), Name: c.Name, Number: c.Number, Logo: c.Logo,
			Category: OwnCategory, StreamURL: ownKey(c.ID)}
	}
	if _, err := s.applyCatalog(ctx, tx, id, channels, liveTally(channels), at); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE sources SET refreshed_at = ?, refresh_error = '' WHERE id = ?", formatTime(at), id)
	return err
}

// SetOwnPicks replaces what an own channel plays, and lays its schedule out
// again from the end of the programme on at the given time: the programmes
// after it go. Each pick must name a shelf, a series, a film or an episode
// of a Jellyfin or Plex server or of a folder (D158); a *PickError says
// which does not.
func (s *Store) SetOwnPicks(ctx context.Context, id int64, picks []OwnPick, at time.Time) error {
	return s.setOwnPicks(ctx, id, 0, picks, at)
}

// tooManyPicks returns a *PickError if a list would have more picks than it
// plays.
func tooManyPicks(picks []OwnPick) error {
	if len(picks) > MaxOwnPicks {
		return &PickError{Text: fmt.Sprintf("A list plays at most %d picks.", MaxOwnPicks)}
	}
	return nil
}

// CheckOwnPicks returns a *PickError if SetOwnPicks would refuse picks, and
// changes nothing, so that a change of several things can be refused before
// any of them is saved.
func (s *Store) CheckOwnPicks(ctx context.Context, picks []OwnPick) error {
	if err := tooManyPicks(picks); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, p := range picks {
			if err := checkPick(ctx, tx, p); err != nil {
				return err
			}
		}
		return nil
	})
	var pe *PickError
	if err != nil && !errors.As(err, &pe) {
		return fmt.Errorf("store: check picks: %w", err)
	}
	return err
}

// SetOwnBlockPicks replaces what a block of an own channel plays, as
// SetOwnPicks does for its main list. ErrNotFound says that the channel
// has no such block.
func (s *Store) SetOwnBlockPicks(ctx context.Context, id, block int64, picks []OwnPick, at time.Time) error {
	if block <= 0 {
		return ErrNotFound
	}
	return s.setOwnPicks(ctx, id, block, picks, at)
}

// setOwnPicks replaces the picks of an own channel's list: its main list
// for block 0.
func (s *Store) setOwnPicks(ctx context.Context, id, block int64, picks []OwnPick, at time.Time) error {
	if err := tooManyPicks(picks); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE own_channels SET changed_at = ? WHERE id = ?", formatTime(at), id)
		if err == nil {
			err = mustAffect(res)
		}
		if err != nil {
			return err
		}
		if block != 0 {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM own_blocks WHERE id = ? AND channel_id = ?", block, id).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return ErrNotFound
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM own_channel_picks WHERE channel_id = ? AND block = ?", id, block); err != nil {
			return err
		}
		for i, p := range picks {
			if err := checkPick(ctx, tx, p); err != nil {
				return err
			}
			var category, title, season, episode any
			switch p.Kind {
			case PickShelf:
				category = p.CategoryID
			case PickSeason:
				title, season = p.TitleID, p.Season
			case PickSeries, PickFilm:
				title = p.TitleID
			case PickEpisode:
				episode = p.EpisodeID
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO own_channel_picks (channel_id, block, position, kind, category_id, title_id, season, episode_id)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, block, i+1, p.Kind, category, title, season, episode); err != nil {
				return err
			}
		}
		return dropAfterOn(ctx, tx, id, at)
	})
	var pe *PickError
	if err != nil && !errors.As(err, &pe) && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: picks of own channel %d: %w", id, err)
	}
	return err
}

// dropAfterOn removes an own channel's programmes that start after the one
// on at at, or all from at if none is on, so that its schedule is laid out
// again from there.
func dropAfterOn(ctx context.Context, tx *sql.Tx, id int64, at time.Time) error {
	ms := at.UnixMilli()
	var stop int64
	err := tx.QueryRowContext(ctx, `
		SELECT stop FROM own_programmes WHERE channel_id = ? AND start <= ? AND stop > ?`, id, ms, ms).Scan(&stop)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		stop = ms
	case err != nil:
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM own_programmes WHERE channel_id = ? AND start >= ?", id, stop)
	return err
}

// ownLibrarySQL is the condition, on a source s, that its films and series
// can be picked: a Jellyfin or Plex server's, or a folder's (D158).
const ownLibrarySQL = `s.type IN ('` + source.TypeJellyfin + `', '` + source.TypePlex + `', '` + source.TypeFolder + `')`

// ownOnSQL is the condition, on a source s, that its films and series play
// on own channels now and are offered to pick: a library source's that is
// turned on. What a source that is turned off lists stays picked, and
// plays again once it is turned on.
const ownOnSQL = `s.enabled = 1 AND ` + ownLibrarySQL

// checkPick checks that a pick names something of a library source that an
// own channel may play.
func checkPick(ctx context.Context, tx *sql.Tx, p OwnPick) error {
	var q string
	var args []any
	var what string
	switch p.Kind {
	case PickShelf:
		q, args, what = `SELECT `+ownLibrarySQL+` FROM library_categories c JOIN sources s ON s.id = c.source_id WHERE c.id = ?`,
			[]any{p.CategoryID}, "shelf"
	case PickSeries, PickSeason:
		q, args, what = `SELECT `+ownLibrarySQL+` FROM titles t JOIN sources s ON s.id = t.source_id
			WHERE t.id = ? AND t.kind = 'series' AND t.missing_since IS NULL`, []any{p.TitleID}, "series"
		if p.Kind == PickSeason && p.Season < 0 {
			return &PickError{Text: "A season's number is 0 or more."}
		}
	case PickFilm:
		q, args, what = `SELECT `+ownLibrarySQL+` FROM titles t JOIN sources s ON s.id = t.source_id
			WHERE t.id = ? AND t.kind = 'movie' AND t.missing_since IS NULL`, []any{p.TitleID}, "film"
	case PickEpisode:
		q, args, what = `SELECT `+ownLibrarySQL+` FROM episodes e JOIN titles t ON t.id = e.title_id JOIN sources s ON s.id = t.source_id
			WHERE e.id = ? AND e.missing_since IS NULL`, []any{p.EpisodeID}, "episode"
	default:
		return &PickError{Text: "A pick is a shelf, a series, a season, a film or an episode."}
	}
	var ok bool
	err := tx.QueryRowContext(ctx, q, args...).Scan(&ok)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return &PickError{Text: "No such " + what + "."}
	case err != nil:
		return err
	case !ok:
		return &PickError{Text: "A channel plays the films and series of Jellyfin and Plex servers and folders, not a provider's."}
	}
	return nil
}

// OwnItem is a film or an episode that an own channel plays, in its list's
// order.
type OwnItem struct {
	TitleID   int64 // the film, or the episode's series
	EpisodeID int64 // the episode, 0 for a film
	SourceID  int64
	Name      string // the film's name, or the episode's label
	// Length is how long it lasts, in seconds, 0 if not known: as ffprobe
	// measured its file, which Measured says, or else as a media server
	// says. A folder's files, which Folder says, have a length once
	// measured.
	Length   float64
	Measured bool
	Folder   bool
}

// ownItemColumns are an OwnItem's columns, of a title t, an episode e (NULL
// for a film), its media m, and its source s.
const ownItemColumns = `t.id, COALESCE(e.id, 0), t.source_id,
	CASE WHEN e.id IS NULL THEN t.name ELSE t.name || ' S' || e.season || ' E' || e.number END,
	json_extract(m.info, '$.duration'),
	CASE WHEN s.type = '` + source.TypeFolder + `' THEN 0
		WHEN e.id IS NULL THEN COALESCE(json_extract(t.details, '$.duration'), 0)
		ELSE e.duration END,
	s.type = '` + source.TypeFolder + `'`

func scanOwnItem(row rowScanner) (OwnItem, error) {
	var it OwnItem
	var measured sql.NullFloat64
	var told float64
	err := row.Scan(&it.TitleID, &it.EpisodeID, &it.SourceID, &it.Name, &measured, &told, &it.Folder)
	if measured.Valid && measured.Float64 > 0 {
		it.Length, it.Measured = measured.Float64, true
	} else {
		it.Length = told
	}
	return it, err
}

// OwnItems returns the films and episodes that an own channel's main list
// plays, as ownListItems does.
func (s *Store) OwnItems(ctx context.Context, id int64) ([]OwnItem, error) {
	return s.ownListItems(ctx, id, 0)
}

// ownListItems returns the films and episodes that a list of an own
// channel plays, its main list for block 0, in order: each pick's in turn,
// a series' episodes by season and number, a shelf's titles in their
// source's order, each series on it with its episodes. What its source no
// longer lists is left out, and so is what a source that is turned off
// lists, and a series whose episodes have not been read yet.
func (s *Store) ownListItems(ctx context.Context, id, block int64) ([]OwnItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+ownItemColumns+`
		FROM own_channel_picks p
			JOIN titles t ON t.missing_since IS NULL AND (t.id = p.title_id
				OR p.kind = 'shelf' AND t.category_id = p.category_id
				OR p.kind = 'episode' AND t.id = (SELECT title_id FROM episodes WHERE id = p.episode_id))
			JOIN sources s ON s.id = t.source_id
			LEFT JOIN episodes e ON t.kind = 'series' AND e.title_id = t.id AND e.missing_since IS NULL
				AND (p.kind IN ('series', 'shelf') OR p.kind = 'season' AND e.season = p.season OR p.kind = 'episode' AND e.id = p.episode_id)
			LEFT JOIN media m ON m.title_id = t.id AND m.episode_id = COALESCE(e.id, 0)
		WHERE p.channel_id = ? AND p.block = ? AND `+ownOnSQL+` AND (t.kind = 'movie' OR e.id IS NOT NULL)
		ORDER BY p.position, t.position, e.season, e.number, e.position`, id, block)
	if err != nil {
		return nil, fmt.Errorf("store: items of own channel %d: %w", id, err)
	}
	defer rows.Close()
	out := []OwnItem{}
	for rows.Next() {
		it, err := scanOwnItem(rows)
		if err != nil {
			return nil, fmt.Errorf("store: items of own channel %d: %w", id, err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// OwnLists is what an own channel's schedule is laid out from: its main
// list's films and episodes and its order, and its blocks, each with its
// films and episodes (D163).
type OwnLists struct {
	Order  string
	Items  []OwnItem
	Blocks []OwnBlock
}

// All returns the films and episodes of every list, the main list's first.
func (l OwnLists) All() []OwnItem {
	out := append([]OwnItem{}, l.Items...)
	for _, b := range l.Blocks {
		out = append(out, b.Items...)
	}
	return out
}

// OwnLists returns what an own channel's schedule is laid out from, or
// ErrNotFound.
func (s *Store) OwnLists(ctx context.Context, id int64) (OwnLists, error) {
	var l OwnLists
	err := s.db.QueryRowContext(ctx, "SELECT play_order FROM own_channels WHERE id = ?", id).Scan(&l.Order)
	if errors.Is(err, sql.ErrNoRows) {
		return OwnLists{}, ErrNotFound
	}
	if err == nil {
		l.Items, err = s.ownListItems(ctx, id, 0)
	}
	if err == nil {
		l.Blocks, err = s.ownBlocks(ctx, id)
	}
	for i := range l.Blocks {
		if err == nil {
			l.Blocks[i].Items, err = s.ownListItems(ctx, id, l.Blocks[i].ID)
		}
	}
	if err != nil {
		return OwnLists{}, fmt.Errorf("store: lists of own channel %d: %w", id, err)
	}
	return l, nil
}

// OwnSeries returns the series that an own channel plays, on their own or
// on its shelves, with when their episodes were last read: the zero time
// if never.
func (s *Store) OwnSeries(ctx context.Context, id int64) (map[int64]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT t.id, t.details_at
		FROM own_channel_picks p JOIN titles t ON t.kind = 'series' AND t.missing_since IS NULL
			AND (t.id = p.title_id OR p.kind = 'shelf' AND t.category_id = p.category_id)
		JOIN sources s ON s.id = t.source_id
		WHERE p.channel_id = ? AND `+ownOnSQL, id)
	if err != nil {
		return nil, fmt.Errorf("store: series of own channel %d: %w", id, err)
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var tid int64
		var at sql.NullString
		if err := rows.Scan(&tid, &at); err != nil {
			return nil, err
		}
		var when time.Time
		if at.Valid {
			if when, err = parseTime(at.String); err != nil {
				return nil, err
			}
		}
		out[tid] = when
	}
	return out, rows.Err()
}

// OwnSources returns the sources of what an own channel plays, which an
// account must use to play it (D114, D161).
func (s *Store) OwnSources(ctx context.Context, id int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT COALESCE(c.source_id, t.source_id, et.source_id)
		FROM own_channel_picks p
			LEFT JOIN library_categories c ON c.id = p.category_id
			LEFT JOIN titles t ON t.id = p.title_id
			LEFT JOIN episodes e ON e.id = p.episode_id LEFT JOIN titles et ON et.id = e.title_id
		WHERE p.channel_id = ? AND COALESCE(c.source_id, t.source_id, et.source_id) IS NOT NULL
		ORDER BY 1`, id)
	if err != nil {
		return nil, fmt.Errorf("store: sources of own channel %d: %w", id, err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var sid int64
		if err := rows.Scan(&sid); err != nil {
			return nil, err
		}
		out = append(out, sid)
	}
	return out, rows.Err()
}

// ownLockedKeys are the identity keys of the own channels that play a
// locked film or series, or one on a locked shelf (D85): such a channel is
// locked as a locked channel is. A title that its source no longer lists
// plays nothing, so it locks nothing.
const ownLockedKeys = `SELECT '` + OwnKeyPrefix + `' || p.channel_id FROM own_channel_picks p
	JOIN titles t ON t.id = p.title_id
		OR p.kind = 'shelf' AND t.category_id = p.category_id
		OR p.kind = 'episode' AND t.id = (SELECT title_id FROM episodes WHERE id = p.episode_id)
	WHERE t.missing_since IS NULL AND ` + titleLocked

// ownLockedSQL is true of a lineup entry's channel c that is an own channel
// that plays something locked.
const ownLockedSQL = `(c.identity_key IN (` + ownLockedKeys + `) AND c.source_id IN (SELECT id FROM sources WHERE type = '` +
	source.TypeOwn + `'))`

// OwnProgramme is a programme of an own channel's schedule: a film or an
// episode, from its start, between two times.
type OwnProgramme struct {
	Start, Stop        time.Time
	TitleID, EpisodeID int64
	// Item is its place in its list's round when it was laid out, from 0:
	// in the order listed, or in the round's order where the list is
	// shuffled or mixed (D163). List is its block's ID, 0 for the main
	// list, and Round its round of that list.
	Item  int
	Name  string
	List  int64
	Round int
}

// ownProgrammeColumns are an OwnProgramme's columns.
const ownProgrammeColumns = "start, stop, title_id, episode_id, item, name, list, round"

// Length returns how long the programme lasts.
func (p OwnProgramme) Length() time.Duration { return p.Stop.Sub(p.Start) }

func scanOwnProgramme(row rowScanner) (OwnProgramme, error) {
	var p OwnProgramme
	var start, stop int64
	err := row.Scan(&start, &stop, &p.TitleID, &p.EpisodeID, &p.Item, &p.Name, &p.List, &p.Round)
	p.Start, p.Stop = time.UnixMilli(start).UTC(), time.UnixMilli(stop).UTC()
	return p, err
}

// OwnProgrammes returns an own channel's programmes that are on at some
// time between from and to, in order.
func (s *Store) OwnProgrammes(ctx context.Context, id int64, from, to time.Time) ([]OwnProgramme, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+ownProgrammeColumns+` FROM own_programmes
		WHERE channel_id = ? AND stop > ? AND start < ? ORDER BY start`, id, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("store: programmes of own channel %d: %w", id, err)
	}
	defer rows.Close()
	out := []OwnProgramme{}
	for rows.Next() {
		p, err := scanOwnProgramme(rows)
		if err != nil {
			return nil, fmt.Errorf("store: programmes of own channel %d: %w", id, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LastOwnProgramme returns an own channel's last programme laid out, and
// false if none is.
func (s *Store) LastOwnProgramme(ctx context.Context, id int64) (OwnProgramme, bool, error) {
	return s.endOwnProgramme(ctx, id, "DESC")
}

// FirstOwnProgramme returns the first programme kept of an own channel's
// schedule, and false if it has none.
func (s *Store) FirstOwnProgramme(ctx context.Context, id int64) (OwnProgramme, bool, error) {
	return s.endOwnProgramme(ctx, id, "ASC")
}

// OwnPlaces returns, for each list of an own channel, the last programme
// laid out of it, which its place follows (D163), by the list's key: 0 for
// the main list, else the block's ID.
func (s *Store) OwnPlaces(ctx context.Context, id int64) (map[int64]OwnProgramme, error) {
	// SQLite gives the other columns of the row whose start is the
	// greatest.
	rows, err := s.db.QueryContext(ctx, `
		SELECT max(start), stop, title_id, episode_id, item, name, list, round FROM own_programmes
		WHERE channel_id = ? GROUP BY list`, id)
	if err != nil {
		return nil, fmt.Errorf("store: places of own channel %d: %w", id, err)
	}
	defer rows.Close()
	out := map[int64]OwnProgramme{}
	for rows.Next() {
		p, err := scanOwnProgramme(rows)
		if err != nil {
			return nil, fmt.Errorf("store: places of own channel %d: %w", id, err)
		}
		out[p.List] = p
	}
	return out, rows.Err()
}

// OwnLaidAt returns when an own channel's schedule was last laid out, as
// SetOwnLaidAt kept it: the zero time before the first layout.
func (s *Store) OwnLaidAt(ctx context.Context, id int64) (time.Time, error) {
	var ms int64
	err := s.db.QueryRowContext(ctx, "SELECT laid_at FROM own_channels WHERE id = ?", id).Scan(&ms)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("store: own channel %d: %w", id, err)
	}
	if ms == 0 {
		return time.Time{}, nil
	}
	return time.UnixMilli(ms).UTC(), nil
}

// SetOwnLaidAt keeps when an own channel's schedule was laid out.
func (s *Store) SetOwnLaidAt(ctx context.Context, id int64, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, "UPDATE own_channels SET laid_at = ? WHERE id = ?", at.UnixMilli(), id); err != nil {
		return fmt.Errorf("store: own channel %d: %w", id, err)
	}
	return nil
}

// endOwnProgramme returns an own channel's first programme, by start, in
// the order that by says: its last for DESC.
func (s *Store) endOwnProgramme(ctx context.Context, id int64, by string) (OwnProgramme, bool, error) {
	p, err := scanOwnProgramme(s.db.QueryRowContext(ctx, `
		SELECT `+ownProgrammeColumns+` FROM own_programmes
		WHERE channel_id = ? ORDER BY start `+by+` LIMIT 1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return OwnProgramme{}, false, nil
	}
	if err != nil {
		return OwnProgramme{}, false, fmt.Errorf("store: programme of own channel %d: %w", id, err)
	}
	return p, true, nil
}

// AddOwnProgrammes adds programmes to an own channel's schedule, after
// those laid out: one that starts before the last one's end is refused.
func (s *Store) AddOwnProgrammes(ctx context.Context, id int64, list []OwnProgramme) error {
	if len(list) == 0 {
		return nil
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var end int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(max(stop), 0) FROM own_programmes WHERE channel_id = ?", id).Scan(&end); err != nil {
			return err
		}
		for _, p := range list {
			if p.Start.UnixMilli() < end || !p.Stop.After(p.Start) {
				return fmt.Errorf("a programme from %s to %s does not follow the schedule", p.Start, p.Stop)
			}
			end = p.Stop.UnixMilli()
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO own_programmes (channel_id, start, stop, title_id, episode_id, item, name, list, round)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, p.Start.UnixMilli(), end, p.TitleID, p.EpisodeID, p.Item, p.Name,
				p.List, p.Round); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: programmes of own channel %d: %w", id, err)
	}
	return nil
}

// DropOwnProgrammes removes an own channel's programmes that start at from
// or later, so that its schedule is laid out again from there.
func (s *Store) DropOwnProgrammes(ctx context.Context, id int64, from time.Time) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM own_programmes WHERE channel_id = ? AND start >= ?", id, from.UnixMilli()); err != nil {
		return fmt.Errorf("store: programmes of own channel %d: %w", id, err)
	}
	return nil
}

// CountOwnProgrammes returns how many programmes of an own channel end
// after the given time.
func (s *Store) CountOwnProgrammes(ctx context.Context, id int64, after time.Time) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM own_programmes WHERE channel_id = ? AND stop > ?",
		id, after.UnixMilli()).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: programmes of own channel %d: %w", id, err)
	}
	return n, nil
}

// DropOwnProgrammesAfterOn removes the programmes of an own channel that
// start after the one on at the given time, or from that time if none is
// on, so that its schedule is laid out again from there.
func (s *Store) DropOwnProgrammesAfterOn(ctx context.Context, id int64, at time.Time) error {
	if err := s.inTx(ctx, func(tx *sql.Tx) error { return dropAfterOn(ctx, tx, id, at) }); err != nil {
		return fmt.Errorf("store: programmes of own channel %d: %w", id, err)
	}
	return nil
}

// PruneOwnProgrammes removes the programmes of every own channel that
// ended before the given time, but for the last of each of its lists,
// which its place follows (D163), and of its schedule.
func (s *Store) PruneOwnProgrammes(ctx context.Context, before time.Time) error {
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM own_programmes WHERE stop < ?1
			AND (start < (SELECT max(o.start) FROM own_programmes o
					WHERE o.channel_id = own_programmes.channel_id AND o.list = own_programmes.list)
				OR list <> 0 AND list NOT IN (SELECT b.id FROM own_blocks b WHERE b.channel_id = own_programmes.channel_id))
			AND start < (SELECT max(o.start) FROM own_programmes o WHERE o.channel_id = own_programmes.channel_id)`,
		before.UnixMilli()); err != nil {
		return fmt.Errorf("store: old programmes of own channels: %w", err)
	}
	return nil
}

// OwnPlayable returns what plays a film, or an episode where episodeID is
// not 0, for an own channel: as PlayableMovie and PlayableEpisode do, but
// whether or not devices see the title, since the administrator picked it
// for the channel. Its source must be an enabled library source that a
// channel may play (D158), and still list it; otherwise ErrNotFound.
func (s *Store) OwnPlayable(ctx context.Context, titleID, episodeID int64) (PlayableItem, error) {
	var p PlayableItem
	var key, file, sourceName, sourceType string
	var sealed []byte
	var err error
	if episodeID == 0 {
		p = PlayableItem{Kind: KindMovie, ID: titleID, TitleID: titleID}
		err = s.db.QueryRowContext(ctx, `
			SELECT t.source_id, t.name, t.source_key, t.container, t.file, s.name, s.type,
				(SELECT secret FROM source_secrets WHERE source_id = s.id)
			FROM titles t JOIN sources s ON s.id = t.source_id
			WHERE t.id = ? AND t.kind = ? AND t.missing_since IS NULL AND `+ownOnSQL, titleID, KindMovie).Scan(
			&p.SourceID, &p.Name, &key, &p.Container, &file, &sourceName, &sourceType, &sealed)
		if err == nil {
			p.Key = key
			err = s.libraryStream(&p, sourceName, sourceType, sealed, "movie", key, file)
		}
	} else {
		p = PlayableItem{Kind: KindEpisode, ID: episodeID, TitleID: titleID}
		var series string
		var season, number int
		err = s.db.QueryRowContext(ctx, `
			SELECT t.source_id, t.name, e.season, e.number, e.source_key, e.container, e.file, s.name, s.type,
				(SELECT secret FROM source_secrets WHERE source_id = s.id)
			FROM episodes e JOIN titles t ON t.id = e.title_id JOIN sources s ON s.id = t.source_id
			WHERE e.id = ? AND t.id = ? AND e.missing_since IS NULL AND t.missing_since IS NULL AND `+ownOnSQL,
			episodeID, titleID).Scan(&p.SourceID, &series, &season, &number, &key, &p.Container, &file, &sourceName,
			&sourceType, &sealed)
		if err == nil {
			p.Name, p.Key = EpisodeLabel(series, season, number), key
			err = s.libraryStream(&p, sourceName, sourceType, sealed, "series", key, file)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return PlayableItem{}, ErrNotFound
	}
	if err != nil {
		return PlayableItem{}, fmt.Errorf("store: title %d, episode %d of an own channel: %w", titleID, episodeID, err)
	}
	return p, nil
}

// OwnChoice is something that an own channel can play, as the admin
// offers it: a shelf, a film or a series of a library source (D158).
type OwnChoice struct {
	ID     int64  // the shelf's category ID, or the title's ID
	Kind   string // KindMovie or KindSeries
	Name   string
	Year   int    // 0 if not known, and for a shelf
	Source string // its source's name
	Count  int    // a shelf's titles
}

// OwnShelfChoices returns the shelves of the library sources that an own
// channel can play, by source and in their order, each with its titles.
func (s *Store) OwnShelfChoices(ctx context.Context) ([]OwnChoice, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.kind, c.name, s.name, count(t.id)
		FROM library_categories c JOIN sources s ON s.id = c.source_id
			JOIN titles t ON t.category_id = c.id AND t.missing_since IS NULL
		WHERE `+ownOnSQL+`
		GROUP BY c.id ORDER BY s.name, c.kind, c.position`)
	if err != nil {
		return nil, fmt.Errorf("store: shelves to pick: %w", err)
	}
	defer rows.Close()
	out := []OwnChoice{}
	for rows.Next() {
		var c OwnChoice
		if err := rows.Scan(&c.ID, &c.Kind, &c.Name, &c.Source, &c.Count); err != nil {
			return nil, fmt.Errorf("store: shelves to pick: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// OwnTitleChoices returns at most limit films and series of the library
// sources that an own channel can play whose names hold text, whatever its
// case and accents, by name.
func (s *Store) OwnTitleChoices(ctx context.Context, text string, limit int) ([]OwnChoice, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.kind, t.name, t.year, s.name
		FROM titles t JOIN sources s ON s.id = t.source_id
		WHERE t.missing_since IS NULL AND `+ownOnSQL+` AND `+titleFolded+` LIKE ? ESCAPE '\'
		ORDER BY lower(t.name), t.year, t.id LIMIT ?`, likeText(strings.TrimSpace(text)), limit)
	if err != nil {
		return nil, fmt.Errorf("store: titles to pick: %w", err)
	}
	defer rows.Close()
	out := []OwnChoice{}
	for rows.Next() {
		var c OwnChoice
		if err := rows.Scan(&c.ID, &c.Kind, &c.Name, &c.Year, &c.Source); err != nil {
			return nil, fmt.Errorf("store: titles to pick: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// OwnSeriesChoice returns a series of a library source that an own channel
// can play, or ErrNotFound.
func (s *Store) OwnSeriesChoice(ctx context.Context, id int64) (OwnChoice, error) {
	var c OwnChoice
	err := s.db.QueryRowContext(ctx, `
		SELECT t.id, t.kind, t.name, t.year, s.name
		FROM titles t JOIN sources s ON s.id = t.source_id
		WHERE t.id = ? AND t.kind = 'series' AND t.missing_since IS NULL AND `+ownOnSQL, id).Scan(
		&c.ID, &c.Kind, &c.Name, &c.Year, &c.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return OwnChoice{}, ErrNotFound
	}
	if err != nil {
		return OwnChoice{}, fmt.Errorf("store: series %d to pick: %w", id, err)
	}
	return c, nil
}

// OwnLaidWith returns what an own channel could play when its schedule was
// last laid out, as SetOwnLaidWith kept it: "" until the first layout
// that keeps it (D162).
func (s *Store) OwnLaidWith(ctx context.Context, id int64) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT laid_with FROM own_channels WHERE id = ?", id).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: own channel %d: %w", id, err)
	}
	return v, nil
}

// SetOwnLaidWith keeps what an own channel could play when its schedule
// was laid out.
func (s *Store) SetOwnLaidWith(ctx context.Context, id int64, v string) error {
	if _, err := s.db.ExecContext(ctx, "UPDATE own_channels SET laid_with = ? WHERE id = ?", v, id); err != nil {
		return fmt.Errorf("store: own channel %d: %w", id, err)
	}
	return nil
}

// OwnFilmsToRead returns up to limit films that an own channel plays whose
// details have not been read, in the order of its picks: its guide takes
// their plots from them (D162).
func (s *Store) OwnFilmsToRead(ctx context.Context, id int64, limit int) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id
		FROM own_channel_picks p JOIN titles t ON t.kind = ? AND t.missing_since IS NULL AND t.details_at IS NULL
			AND (t.id = p.title_id OR p.kind = 'shelf' AND t.category_id = p.category_id)
		JOIN sources s ON s.id = t.source_id
		WHERE p.channel_id = ? AND `+ownOnSQL+`
		GROUP BY t.id ORDER BY min(p.position), t.id LIMIT ?`, KindMovie, id, limit)
	if err != nil {
		return nil, fmt.Errorf("store: films of own channel %d: %w", id, err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var tid int64
		if err := rows.Scan(&tid); err != nil {
			return nil, fmt.Errorf("store: films of own channel %d: %w", id, err)
		}
		out = append(out, tid)
	}
	return out, rows.Err()
}

// ownSubTitle is an episode's line under its series' name in a guide: its
// season and number, and its name where it has one, such as "S1 E2 ·
// Fog".
func ownSubTitle(season, number int, name string) string {
	label := "S" + strconv.Itoa(season) + " E" + strconv.Itoa(number)
	if name = strings.TrimSpace(name); name != "" {
		label += " · " + name
	}
	return label
}

// WriteOwnGuide makes the guide of the built-in source the programmes of
// the own channels that end after from and start before until, as a new
// generation that devices see from then on (D162): a film's name, or a
// series' name with the episode's season, number and name, and the plot
// and the genre that its source gave, where it gave them. It returns how
// many programmes it wrote; with no built-in source, it writes nothing.
func (s *Store) WriteOwnGuide(ctx context.Context, from, until, at time.Time) (int, error) {
	src, ok, err := s.OwnSource(ctx)
	if err != nil || !ok {
		return 0, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, p.start, p.stop, t.name, e.id IS NOT NULL, COALESCE(e.season, 0), COALESCE(e.number, 0),
			COALESCE(e.name, ''),
			COALESCE(NULLIF(e.plot, ''), NULLIF(json_extract(t.details, '$.plot'), ''), json_extract(t.summary, '$.plot'), ''),
			COALESCE(NULLIF(json_extract(t.details, '$.genre'), ''), json_extract(t.summary, '$.genre'), '')
		FROM own_programmes p
		JOIN channels c ON c.source_id = ? AND c.identity_key = ? || p.channel_id AND c.missing_since IS NULL
		JOIN titles t ON t.id = p.title_id
		LEFT JOIN episodes e ON p.episode_id <> 0 AND e.id = p.episode_id
		WHERE p.stop > ? AND p.start < ?
		ORDER BY c.id, p.start`, src, OwnKeyPrefix, from.UnixMilli(), until.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("store: the guide of the own channels: %w", err)
	}
	var list []GuideProgramme
	for rows.Next() {
		var p GuideProgramme
		var start, stop int64
		var episode bool
		var season, number int
		var name string
		if err := rows.Scan(&p.ChannelID, &start, &stop, &p.Title, &episode, &season, &number, &name, &p.Description,
			&p.Category); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: the guide of the own channels: %w", err)
		}
		p.Start, p.Stop = time.UnixMilli(start).UTC(), time.UnixMilli(stop).UTC()
		if episode {
			p.SubTitle = ownSubTitle(season, number, name)
		}
		list = append(list, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, fmt.Errorf("store: the guide of the own channels: %w", err)
	}
	w, err := s.BeginGuide(ctx, src)
	if err != nil {
		return 0, err
	}
	for _, p := range list {
		if err := w.Add(ctx, p); err != nil {
			return 0, err
		}
	}
	if err := w.Commit(ctx, at, ""); err != nil {
		return 0, err
	}
	return len(list), nil
}
