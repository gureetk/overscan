// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The guide (D51). Each source's guide is read as a whole into a new
// generation of its programmes, written a batch at a time, which then
// replaces the old one in a single step (schema 12).

// GuideState is what the last read of a source's guide found.
type GuideState struct {
	ReadAt     time.Time // zero if no read has ended
	ReadFrom   string    // a hash of what that read used: the address, and how it matched
	Error      string    // why it failed, "" if it worked
	Channels   int       // channels it found programmes for
	Programmes int
	Listed     bool // the source's playlist names a guide
}

// GuideAddressHash returns a hash of a guide's address, and of anything
// else that the reader adds to it, for GuideState.ReadFrom: a hash, since
// the address can hold credentials.
func GuideAddressHash(address string) string {
	sum := sha256.Sum256([]byte("overscan guide address\x00" + address))
	return hex.EncodeToString(sum[:8])
}

func guideContext(sourceID int64) string { return "source-guide/" + strconv.FormatInt(sourceID, 10) }

// SetListedGuide records the guide's address that a source's playlist names
// (url-tvg), sealed since it can hold credentials; "" records none.
func (s *Store) SetListedGuide(ctx context.Context, sourceID int64, address string) error {
	var sealed any
	if address != "" {
		b, err := s.seal(guideContext(sourceID), address)
		if err != nil {
			return fmt.Errorf("store: guide of source %d: %w", sourceID, err)
		}
		sealed = b
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO source_guides (source_id, listed_url) VALUES (?, ?)
		ON CONFLICT (source_id) DO UPDATE SET listed_url = excluded.listed_url`, sourceID, sealed)
	if err != nil {
		return fmt.Errorf("store: guide of source %d: %w", sourceID, err)
	}
	return nil
}

// ListedGuide returns the guide's address that a source's playlist names,
// "" if none.
func (s *Store) ListedGuide(ctx context.Context, sourceID int64) (string, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, "SELECT listed_url FROM source_guides WHERE source_id = ?", sourceID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) || err == nil && sealed == nil {
		return "", nil
	}
	var address string
	if err == nil {
		address, err = s.open(guideContext(sourceID), sealed)
	}
	if err != nil {
		return "", fmt.Errorf("store: guide of source %d: %w", sourceID, err)
	}
	return address, nil
}

// SourceGuide returns what the last read of a source's guide found.
func (s *Store) SourceGuide(ctx context.Context, sourceID int64) (GuideState, error) {
	var g GuideState
	var readAt sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT read_at, read_from, read_error, channels, programmes, listed_url IS NOT NULL
		FROM source_guides WHERE source_id = ?`, sourceID).
		Scan(&readAt, &g.ReadFrom, &g.Error, &g.Channels, &g.Programmes, &g.Listed)
	if errors.Is(err, sql.ErrNoRows) {
		return GuideState{}, nil
	}
	if err == nil && readAt.Valid {
		g.ReadAt, err = parseTime(readAt.String)
	}
	if err != nil {
		return GuideState{}, fmt.Errorf("store: guide of source %d: %w", sourceID, err)
	}
	return g, nil
}

// GuideChannel is a channel that a source's guide can give programmes to.
type GuideChannel struct {
	ID          int64
	IdentityKey string // as CatalogChannel has it
	XMLTVID     string
	Name        string
	ArchiveDays int
}

// GuideChannels returns the channels of a source that the source still
// lists, which its guide can give programmes to.
func (s *Store) GuideChannels(ctx context.Context, sourceID int64) ([]GuideChannel, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, identity_key, xmltv_id, name, archive_days FROM channels
		WHERE source_id = ? AND missing_since IS NULL ORDER BY position`, sourceID)
	if err != nil {
		return nil, fmt.Errorf("store: guide channels of source %d: %w", sourceID, err)
	}
	defer rows.Close()
	var out []GuideChannel
	for rows.Next() {
		var c GuideChannel
		if err := rows.Scan(&c.ID, &c.IdentityKey, &c.XMLTVID, &c.Name, &c.ArchiveDays); err != nil {
			return nil, fmt.Errorf("store: guide channels of source %d: %w", sourceID, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: guide channels of source %d: %w", sourceID, err)
	}
	return out, nil
}

// GuideProgramme is a programme to store.
type GuideProgramme struct {
	ChannelID   int64
	Start, Stop time.Time
	Title       string
	SubTitle    string
	Description string
	Category    string
}

// guideBatch is how many programmes one transaction of a guide read writes.
const guideBatch = 2000

// GuideWriter writes a new generation of a source's programmes. Make one
// with BeginGuide, Add programmes, then Commit it or Abort it.
type GuideWriter struct {
	s          *Store
	sourceID   int64
	generation int64
	old        int64 // the generation that devices see until Commit
	batch      []GuideProgramme
	channels   map[int64]bool
	count      int
	keep       time.Duration // how long past programmes are carried over, at least; 0 for none
	icons      map[int64]string
}

// SetIcon records the icon of the guide's channel that a channel of the
// source matched (D141). Commit keeps the icons set, and none for the
// source's other channels.
func (w *GuideWriter) SetIcon(channelID int64, icon string) {
	if w.icons == nil {
		w.icons = map[int64]string{}
	}
	w.icons[channelID] = icon
}

// keepIcons gives the source's channels the icons set, and the others none.
func (w *GuideWriter) keepIcons(ctx context.Context) error {
	return w.s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id, guide_icon FROM channels WHERE source_id = ?", w.sourceID)
		if err != nil {
			return err
		}
		changed := map[int64]string{}
		for rows.Next() {
			var id int64
			var have string
			if err := rows.Scan(&id, &have); err != nil {
				rows.Close()
				return err
			}
			if want := w.icons[id]; want != have {
				changed[id] = want
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(changed) == 0 {
			return nil
		}
		update, err := tx.PrepareContext(ctx, "UPDATE channels SET guide_icon = ? WHERE id = ?")
		if err != nil {
			return err
		}
		defer update.Close()
		for id, icon := range changed {
			if _, err := update.ExecContext(ctx, icon, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// BeginGuide starts a new generation of a source's programmes, and clears
// away any that an interrupted read left.
func (s *Store) BeginGuide(ctx context.Context, sourceID int64) (*GuideWriter, error) {
	var current int64
	err := s.db.QueryRowContext(ctx, "SELECT generation FROM source_guides WHERE source_id = ?", sourceID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx, "INSERT INTO source_guides (source_id) VALUES (?)", sourceID)
	}
	if err != nil {
		return nil, fmt.Errorf("store: guide of source %d: %w", sourceID, err)
	}
	w := &GuideWriter{s: s, sourceID: sourceID, generation: current + 1, old: current, channels: map[int64]bool{}}
	if err := s.deleteProgrammes(ctx, sourceID, current, false); err != nil {
		return nil, err
	}
	return w, nil
}

// Add adds a programme to the new generation.
func (w *GuideWriter) Add(ctx context.Context, p GuideProgramme) error {
	w.batch = append(w.batch, p)
	if len(w.batch) < guideBatch {
		return nil
	}
	return w.flush(ctx)
}

func (w *GuideWriter) flush(ctx context.Context) error {
	if len(w.batch) == 0 {
		return nil
	}
	err := w.s.inTx(ctx, func(tx *sql.Tx) error {
		insert, err := tx.PrepareContext(ctx, `
			INSERT INTO programmes (source_id, generation, channel_id, start, stop, title, folded, subtitle, description, category)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, p := range w.batch {
			if _, err := insert.ExecContext(ctx, w.sourceID, w.generation, p.ChannelID, p.Start.Unix(), p.Stop.Unix(),
				p.Title, foldedColumn(p.Title), p.SubTitle, p.Description, p.Category); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: guide of source %d: %w", w.sourceID, err)
	}
	for _, p := range w.batch {
		w.channels[p.ChannelID] = true
	}
	w.count += len(w.batch)
	w.batch = w.batch[:0]
	return nil
}

// KeepPast makes Commit carry over, from the generation that devices see
// now, the programmes that have ended that the new one lacks (D83): those
// that ended within behind of the commit, or within their channel's days of
// archive where it keeps more, and before the new generation's first
// programme on their channel, for channels that their source still lists
// and brings (D135). A guide that lists only what is to come then
// still shows what was on, and its archive can be played.
func (w *GuideWriter) KeepPast(behind time.Duration) { w.keep = behind }

// Commit makes the new generation the one devices see, records the read
// as done at the given time from the address with the given hash, and
// deletes the old generation.
func (w *GuideWriter) Commit(ctx context.Context, at time.Time, from string) error {
	if err := w.flush(ctx); err != nil {
		return err
	}
	channels, count := len(w.channels), w.count
	if w.keep > 0 && w.old > 0 {
		var err error
		if channels, count, err = w.carryPast(ctx, at); err != nil {
			return fmt.Errorf("store: guide of source %d: %w", w.sourceID, err)
		}
	}
	_, err := w.s.db.ExecContext(ctx, `
		UPDATE source_guides SET generation = ?, read_at = ?, read_from = ?, read_error = '', channels = ?, programmes = ?
		WHERE source_id = ?`, w.generation, formatTime(at), from, channels, count, w.sourceID)
	if err == nil {
		err = w.keepIcons(ctx)
	}
	if err != nil {
		return fmt.Errorf("store: guide of source %d: %w", w.sourceID, err)
	}
	return w.s.deleteProgrammes(ctx, w.sourceID, w.generation, false)
}

// carryPast copies the old generation's past programmes that the new one
// lacks into it, as KeepPast says, and returns how many channels and
// programmes the new generation then has.
func (w *GuideWriter) carryPast(ctx context.Context, now time.Time) (int, int, error) {
	_, err := w.s.db.ExecContext(ctx, `
		INSERT INTO programmes (source_id, generation, channel_id, start, stop, title, folded, subtitle, description, category)
		SELECT o.source_id, ?, o.channel_id, o.start, o.stop, o.title, o.folded, o.subtitle, o.description, o.category
		FROM programmes o JOIN channels c ON c.id = o.channel_id
		WHERE o.source_id = ? AND o.generation = ? AND o.stop <= ? AND c.missing_since IS NULL
			AND o.stop > ? - max(?, c.archive_days * 86400)
			AND o.stop <= COALESCE((SELECT min(n.start) FROM programmes n
				WHERE n.channel_id = o.channel_id AND n.generation = ?), ?)`,
		w.generation, w.sourceID, w.old, now.Unix(), now.Unix(), int64(w.keep/time.Second), w.generation, now.Unix())
	if err != nil {
		return 0, 0, err
	}
	var channels, count int
	err = w.s.db.QueryRowContext(ctx, `
		SELECT count(DISTINCT channel_id), count(*) FROM programmes WHERE source_id = ? AND generation = ?`,
		w.sourceID, w.generation).Scan(&channels, &count)
	return channels, count, err
}

// Abort deletes the new generation, keeps the old one, and records why the
// read failed, at the given time, from the address with the given hash.
func (w *GuideWriter) Abort(ctx context.Context, at time.Time, from, why string) error {
	if err := w.s.deleteProgrammes(ctx, w.sourceID, w.generation, true); err != nil {
		return err
	}
	if _, err := w.s.db.ExecContext(ctx, `
		UPDATE source_guides SET read_at = ?, read_from = ?, read_error = ? WHERE source_id = ?`,
		formatTime(at), from, why, w.sourceID); err != nil {
		return fmt.Errorf("store: guide of source %d: %w", w.sourceID, err)
	}
	return nil
}

// Count returns how many programmes the writer has added, and for how many
// channels, so far.
func (w *GuideWriter) Count() (programmes, channels int) {
	more := map[int64]bool{}
	for _, p := range w.batch {
		if !w.channels[p.ChannelID] {
			more[p.ChannelID] = true
		}
	}
	return w.count + len(w.batch), len(w.channels) + len(more)
}

// deleteProgrammes deletes a source's programmes, a batch at a time: those
// of the given generation if only is true, and otherwise all but those.
func (s *Store) deleteProgrammes(ctx context.Context, sourceID, generation int64, only bool) error {
	cond := "generation <> ?"
	if only {
		cond = "generation = ?"
	}
	for {
		res, err := s.db.ExecContext(ctx, `
			DELETE FROM programmes WHERE id IN (
				SELECT id FROM programmes WHERE source_id = ? AND `+cond+` LIMIT ?)`,
			sourceID, generation, guideBatch)
		var n int
		if err == nil {
			n, err = rowsAffected(res)
		}
		if err != nil {
			return fmt.Errorf("store: guide of source %d: %w", sourceID, err)
		}
		if n < guideBatch {
			return nil
		}
	}
}

// Programme is a programme of a channel, as devices see it.
type Programme struct {
	ID          int64
	Start, Stop time.Time
	Title       string
	SubTitle    string
	Description string
	Category    string
	// Placeholder is true of a placeholder programme, named after its
	// channel, where it has none (D142).
	Placeholder bool
}

// Programmes returns the programmes of a channel that end after from and
// start before to, by start time, from the generation that devices see.
func (s *Store) Programmes(ctx context.Context, channelID int64, from, to time.Time) ([]Programme, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.start, p.stop, p.title, p.subtitle, p.description, p.category
		FROM programmes p JOIN source_guides g ON g.source_id = p.source_id AND g.generation = p.generation
		WHERE p.channel_id = ? AND p.start >= ? AND p.start < ? AND p.stop > ?
		ORDER BY p.start`, channelID, from.Add(-longestProgramme).Unix(), to.Unix(), from.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: programmes of channel %d: %w", channelID, err)
	}
	defer rows.Close()
	var out []Programme
	for rows.Next() {
		var p Programme
		var start, stop int64
		if err := rows.Scan(&p.ID, &start, &stop, &p.Title, &p.SubTitle, &p.Description, &p.Category); err != nil {
			return nil, fmt.Errorf("store: programmes of channel %d: %w", channelID, err)
		}
		p.Start, p.Stop = time.Unix(start, 0).UTC(), time.Unix(stop, 0).UTC()
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: programmes of channel %d: %w", channelID, err)
	}
	return out, nil
}

// longestProgramme bounds how long before a window a programme that overlaps
// it can start, so that queries can use the index on start.
const longestProgramme = 48 * time.Hour

// The channel whose programmes a lineup entry shows, and the seconds that
// their times move by. A channel's guide chosen by hand, hc, comes first
// (D140): another channel's, or its own channel's, filled by the guide's
// channel chosen, or none. Else a rule's (D108), else its own channel's.
// The times move as rules say. Queries compare the programmes' own times
// with a window moved back by the shift, so that they keep the index on
// start.
const (
	guideChoiceJoin = `
		LEFT JOIN channel_guide_choices hc ON hc.channel_id = c.id`
	guideChannelSQL = "COALESCE(hc.use_channel, CASE WHEN hc.channel_id IS NULL THEN e.rule_guide_id END, c.id)"
	guideShiftSQL   = "COALESCE(e.rule_guide_shift, 0)"
	// noGuideSQL says that the entry's channel has no guide, chosen by hand.
	noGuideSQL = "(hc.channel_id IS NOT NULL AND hc.use_channel IS NULL AND hc.guide_channel_id IS NULL)"
)

// Where an entry's programmes come from (D139): its guide channel's own
// source's guide, or, for a guide channel that a guide of the household's
// own fills, by a match or by hand, that guide's. guideMatchJoin joins
// the choice by hand hc and that match gm, if any; ownProgrammesJoin joins
// the programmes p of the source's guide that devices see, for an entry
// whose guide channel has no match; and addedProgrammesJoin those of the
// added guide that devices see, for one that has.
const (
	guideMatchJoin = guideChoiceJoin + `
		LEFT JOIN channel_guide_matches gm ON gm.channel_id = ` + guideChannelSQL
	ownProgrammesJoin = guideMatchJoin + `
		JOIN programmes p ON p.channel_id = ` + guideChannelSQL + ` AND gm.channel_id IS NULL AND NOT ` + noGuideSQL + `
		JOIN source_guides sg ON sg.source_id = p.source_id AND sg.generation = p.generation`
	addedProgrammesJoin = guideChoiceJoin + `
		JOIN channel_guide_matches gm ON gm.channel_id = ` + guideChannelSQL + ` AND NOT ` + noGuideSQL + `
		JOIN guide_channels gc ON gc.id = gm.guide_channel_id
		JOIN guides gg ON gg.id = gc.guide_id
		JOIN guide_programmes p ON p.channel_id = gc.id AND p.generation = gg.generation`
)

// The ID of a programme of a guide of the household's own is its row's ID
// below zero, so that it never is that of a source's programme.
const programmeIDSQL = "(CASE WHEN gm.channel_id IS NULL THEN p.id ELSE -p.id END)"

// anyGuideMatches reports whether a guide of the household's own fills any
// channel, so that queries for its programmes can be left out when none
// does.
func (s *Store) anyGuideMatches(ctx context.Context) (bool, error) {
	var any bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM channel_guide_matches)").Scan(&any); err != nil {
		return false, fmt.Errorf("store: guide matches: %w", err)
	}
	return any, nil
}

// entryGuide returns the channel whose programmes a lineup entry shows,
// the seconds that their times move by, the guide channel of a guide of
// the household's own that fills that channel, 0 if none does, and
// whether the entry's channel has no guide, chosen by hand. It returns
// ErrNotFound for an entry that devices of the lineup do not see.
func (s *Store) entryGuide(ctx context.Context, lineupID, entryID int64) (channelID, shift, guideChannel int64, none bool, err error) {
	var matched sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT `+guideChannelSQL+`, `+guideShiftSQL+`, gm.guide_channel_id, `+noGuideSQL+
		lineupEntryJoins+guideMatchJoin+`
		WHERE e.id = ? AND e.lineup_id = ? AND `+shownEntry, entryID, lineupID).Scan(&channelID, &shift, &matched, &none)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, false, ErrNotFound
	}
	if err != nil {
		return 0, 0, 0, false, fmt.Errorf("store: lineup entry %d: %w", entryID, err)
	}
	return channelID, shift, matched.Int64, none, nil
}

// EntryProgrammes returns the programmes of a lineup entry's channel that end
// after from and start before to, by start time. It returns ErrNotFound for
// an entry that devices of the lineup do not see.
func (s *Store) EntryProgrammes(ctx context.Context, lineupID, entryID int64, from, to time.Time) ([]Programme, error) {
	channelID, shift, guideChannel, none, err := s.entryGuide(ctx, lineupID, entryID)
	if err != nil || none {
		return nil, err
	}
	moved := time.Duration(shift) * time.Second
	var ps []Programme
	if guideChannel != 0 {
		ps, err = s.guideProgrammes(ctx, guideChannel, from.Add(-moved), to.Add(-moved))
	} else {
		ps, err = s.Programmes(ctx, channelID, from.Add(-moved), to.Add(-moved))
	}
	for i := range ps {
		ps[i].Start, ps[i].Stop = ps[i].Start.Add(moved), ps[i].Stop.Add(moved)
	}
	return ps, err
}

// programmesMarker stands in a query for the join of where its programmes
// p come from, which programmeQueries fills in.
const programmesMarker = "/*programmes*/"

// programmeQueries returns a query of programmes as it runs: once for
// those of the channels' own sources' guides, and once for those of the
// guides of the household's own, unless they fill no channel (D139), by
// a match or by hand (D140).
func (s *Store) programmeQueries(ctx context.Context, query string) ([]string, error) {
	added, err := s.anyGuideMatches(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{strings.Replace(query, programmesMarker, ownProgrammesJoin, 1)}
	if added {
		out = append(out, strings.Replace(query, programmesMarker, addedProgrammesJoin, 1))
	}
	return out, nil
}

// lineupProgrammes runs a query of a lineup's programmes as
// programmeQueries says, and calls row with each of its rows, stopping at
// its first error. Each run's rows come as the query orders them; the
// second run's after the first's.
func (s *Store) lineupProgrammes(ctx context.Context, query string, args []any, row func(*sql.Rows) error) error {
	queries, err := s.programmeQueries(ctx, query)
	if err != nil {
		return err
	}
	for _, q := range queries {
		if err := eachRow(ctx, s.db, q, args, row); err != nil {
			return err
		}
	}
	return nil
}

// rowQuerier is the database, or a transaction in it, as eachRow reads it.
type rowQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// eachRow runs a query and calls fn with each of its rows, stopping at
// fn's first error.
func eachRow(ctx context.Context, db rowQuerier, query string, args []any, fn func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// lineupProgrammeQuery selects the programmes of a lineup's shown entries
// that end after a time and start before another, by entry and then by
// start time, with their times moved as rules say (D108). Its
// programmesMarker takes the join of where they come from, and its
// onlyMarker more conditions.
const lineupProgrammeQuery = `
		SELECT e.id, ` + programmeIDSQL + `, p.start + ` + guideShiftSQL + `, p.stop + ` + guideShiftSQL + `, p.title,
			p.subtitle, p.description, p.category` + lineupEntryJoins + programmesMarker + `
		WHERE e.lineup_id = ? AND ` + shownEntry + ` AND p.start >= ? - ` + guideShiftSQL + ` AND p.start < ? - ` + guideShiftSQL + `
			AND p.stop > ? - ` + guideShiftSQL + onlyMarker + `
		ORDER BY e.id, p.start`

// onlyMarker stands in lineupProgrammeQuery for more conditions.
const onlyMarker = "/*only*/"

// lineupProgrammesOf returns lineupProgrammeQuery and its arguments for the
// programmes of a lineup between from and to, or of the entries given among
// its own.
func lineupProgrammesOf(lineupID int64, from, to time.Time, entryIDs []int64) (string, []any) {
	args := []any{lineupID, from.Add(-longestProgramme).Unix(), to.Unix(), from.Unix()}
	only := ""
	if len(entryIDs) > 0 {
		only = " AND e.id IN (?" + strings.Repeat(", ?", len(entryIDs)-1) + ")"
		for _, id := range entryIDs {
			args = append(args, id)
		}
	}
	query := strings.Replace(lineupProgrammeQuery, onlyMarker, only, 1)
	if len(entryIDs) > 0 {
		// The plus keeps the database from going through every entry of the
		// lineup to find the few asked for: it looks them up by their IDs. A
		// player's guide asks for a few at a time until it has them all,
		// which would take the square of the lineup's length (D205).
		query = strings.Replace(query, "WHERE e.lineup_id = ?", "WHERE +e.lineup_id = ?", 1)
	}
	return query, args
}

// How much of a lineup's guide EachLineupProgramme reads at a time: the
// programmes of at most programmeChannels channels, and no more channels
// once a query has given programmeBytes.
const (
	programmeChannels = 50
	programmeBytes    = 1 << 20
	// programmeOverhead is about what a programme takes beside its texts.
	programmeOverhead = 160
)

// EachLineupProgramme calls fn with each programme of every channel that a
// lineup shows that ends after from and starts before to, each channel's
// programmes together and by start time, without holding them all in
// memory. It stops at fn's first error, which it returns.
//
// It reads some channels at a time, and calls fn only once their query is
// closed: fn may write to a player, which can take as long as it likes, and
// a query that waits for it would hold one of the few connections that the
// whole server shares.
func (s *Store) EachLineupProgramme(ctx context.Context, lineupID int64, from, to time.Time, fn func(entryID int64, p Programme) error) error {
	ids, err := s.shownEntries(ctx, lineupID)
	if err != nil {
		return err
	}
	for some := programmeChannels; len(ids) > 0; {
		ps, n, err := s.programmesOfSome(ctx, lineupID, ids[:min(len(ids), some)], from, to, programmeBytes)
		if err != nil {
			return fmt.Errorf("store: programmes of lineup %d: %w", lineupID, err)
		}
		for _, p := range ps {
			if err := fn(p.entryID, p.Programme); err != nil {
				return err
			}
		}
		ids = ids[n:]
		// Where the texts are long, asking for many more channels than a
		// read gives only has the database sort their programmes in vain.
		some = min(n+n/4+1, programmeChannels)
	}
	return nil
}

// shownEntries returns the IDs of the entries that a lineup shows, in
// rising order.
func (s *Store) shownEntries(ctx context.Context, lineupID int64) ([]int64, error) {
	var ids []int64
	err := eachRow(ctx, s.db, "SELECT e.id"+lineupEntryJoins+" WHERE e.lineup_id = ? AND "+shownEntry+" ORDER BY e.id",
		[]any{lineupID}, func(rows *sql.Rows) error {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store: channels of lineup %d: %w", lineupID, err)
	}
	return ids, nil
}

// entryProgramme is a programme of a lineup entry's channel.
type entryProgramme struct {
	entryID int64
	Programme
}

// programmesOfSome returns the programmes, between from and to, of the
// first n of the lineup entries given, whose IDs rise, and n: all of the
// entries, or as many as a query had read in full when it had given limit
// bytes, one at least.
func (s *Store) programmesOfSome(ctx context.Context, lineupID int64, entryIDs []int64, from, to time.Time, limit int) (out []entryProgramme, n int, err error) {
	query, args := lineupProgrammesOf(lineupID, from, to, entryIDs)
	queries, err := s.programmeQueries(ctx, query)
	if err != nil {
		return nil, 0, err
	}
	n = len(entryIDs)
	enough := errors.New("enough read")
	for _, q := range queries {
		size, last := 0, int64(0)
		err := eachRow(ctx, s.db, q, args, func(rows *sql.Rows) error {
			entryID, p, err := scanEntryProgramme(rows)
			if err != nil {
				return err
			}
			if entryID > entryIDs[n-1] {
				// The query before stopped ahead of this entry.
				return enough
			}
			if entryID != last && size >= limit {
				n = slices.Index(entryIDs, entryID)
				return enough
			}
			last = entryID
			size += programmeOverhead + len(p.Title) + len(p.SubTitle) + len(p.Description) + len(p.Category)
			out = append(out, entryProgramme{entryID, p})
			return nil
		})
		if err != nil && !errors.Is(err, enough) {
			return nil, 0, err
		}
	}
	// The query after can have stopped ahead of entries that the one before
	// read.
	out = slices.DeleteFunc(out, func(p entryProgramme) bool { return p.entryID > entryIDs[n-1] })
	return out, n, nil
}

// scanEntryProgramme reads a row of lineupProgrammeQuery.
func scanEntryProgramme(rows *sql.Rows) (int64, Programme, error) {
	var entryID, start, stop int64
	var p Programme
	if err := rows.Scan(&entryID, &p.ID, &start, &stop, &p.Title, &p.SubTitle, &p.Description, &p.Category); err != nil {
		return 0, Programme{}, err
	}
	p.Start, p.Stop = time.Unix(start, 0).UTC(), time.Unix(stop, 0).UTC()
	return entryID, p, nil
}

// GuideReach returns when the last programme starts of those that a lineup
// shows on the entries given: the zero time if they have none.
func (s *Store) GuideReach(ctx context.Context, lineupID int64, entryIDs ...int64) (time.Time, error) {
	if len(entryIDs) == 0 {
		return time.Time{}, nil
	}
	args := []any{lineupID}
	for _, id := range entryIDs {
		args = append(args, id)
	}
	var last int64
	err := s.lineupProgrammes(ctx, `SELECT COALESCE(max(p.start + `+guideShiftSQL+`), 0)`+lineupEntryJoins+programmesMarker+`
		WHERE e.lineup_id = ? AND `+shownEntry+` AND e.id IN (?`+strings.Repeat(", ?", len(entryIDs)-1)+`)`, args,
		func(rows *sql.Rows) error {
			var at int64
			err := rows.Scan(&at)
			last = max(last, at)
			return err
		})
	if err != nil {
		return time.Time{}, fmt.Errorf("store: how far the guide of lineup %d goes: %w", lineupID, err)
	}
	return timeOrZero(last), nil
}

// LineupProgrammes returns, by lineup entry, the programmes of every channel
// that a lineup shows, or of the entries given, that end after from and
// start before to, by start time. Entries without any are left out.
func (s *Store) LineupProgrammes(ctx context.Context, lineupID int64, from, to time.Time, entryIDs ...int64) (map[int64][]Programme, error) {
	query, args := lineupProgrammesOf(lineupID, from, to, entryIDs)
	out := map[int64][]Programme{}
	err := s.lineupProgrammes(ctx, query, args, func(rows *sql.Rows) error {
		entryID, p, err := scanEntryProgramme(rows)
		if err != nil {
			return err
		}
		out[entryID] = append(out[entryID], p)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: programmes of lineup %d: %w", lineupID, err)
	}
	return out, nil
}
