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
	"time"

	"overscan.gureet.ca/internal/catchup"
	"overscan.gureet.ca/internal/source"
)

// DefaultLineupID is the household's first lineup, created with schema 1.
// New channels join every lineup (D106).
const DefaultLineupID = 1

// MissingGrace is how long a channel that its source stopped listing is kept,
// so that it keeps its ID and number if it comes back.
const MissingGrace = 7 * 24 * time.Hour

// CatalogChannel is a channel as a refresh of its source lists it.
type CatalogChannel struct {
	// IdentityKey stays the same for the same channel across refreshes;
	// each kind of source defines it.
	IdentityKey string
	// AltKey is the key that another kind of source would give the same
	// channel, "" if none. A channel stored under it, and not under
	// IdentityKey, takes IdentityKey, so that a source whose type changes
	// keeps its channels' IDs, numbers and edits.
	AltKey string
	// NameKey and SharedKey are for the channels of playlists, whose
	// IdentityKey is their guide ID's while no other channel has the same,
	// and their name's and group's otherwise: the key that such a channel
	// had, or will have, the other way about. NameKey is set where
	// IdentityKey is the guide ID's, and SharedKey, the guide ID's, where
	// it is not; both are "" for a channel without a guide ID.
	NameKey   string
	SharedKey string
	Name      string
	Number    int    // the source's number, 0 if none
	Logo      string // the source's logo address
	Category  string // "" if none
	XMLTVID   string
	// StreamURL is what the source needs to play the channel: its address,
	// or for an Xtream source, the reference that source.Settings.StreamURL
	// turns into one.
	StreamURL   string
	ArchiveDays int
	// Catchup is how a playlist's channel plays its archive; its zero
	// value for none, and for the channels of other sources, whose archive
	// their kind of source says how to play.
	Catchup catchup.Playlist
	// Adult is set when the source marks the channel as one for adults
	// (D86).
	Adult bool
	// Radio is set when the source lists the channel as a radio station
	// (D87).
	Radio bool
}

// CatalogChanges counts what ApplyCatalog changed.
type CatalogChanges struct {
	Added   int // channels new to the catalog
	Updated int // channels it had already
	Missing int // channels the source stopped listing, or no longer brings
	Purged  int // channels missing for longer than MissingGrace, now removed
	// LeftOut counts the channels that the source listed in categories
	// that it does not bring (D135).
	LeftOut int
	// Over counts the channels of categories that it brings which the read
	// listed and did not keep: those past the most that one source may
	// bring (D205).
	Over int
}

// ApplyCatalog makes the catalog of a source match a refresh that listed
// channels, in order, at the given time. It all happens in one transaction:
// the categories that the refresh listed are recorded, and only the
// channels of those that the source brings are kept (D135); those channels
// are added or updated, the others are marked missing, channels missing for
// longer than MissingGrace are removed with their lineup entries, new
// categories join a group of every lineup (D47, D106), new channels join
// every lineup, under the number they want when that is free and after the
// highest number otherwise (D40), and every lineup's rules run (D107).
func (s *Store) ApplyCatalog(ctx context.Context, sourceID int64, channels []CatalogChannel, at time.Time) (CatalogChanges, error) {
	return s.ApplyRead(ctx, sourceID, channels, liveTally(channels), at)
}

// ApplyRead is ApplyCatalog for a refresh that kept only some of the
// channels that it listed: listed counts them all, by their categories.
func (s *Store) ApplyRead(ctx context.Context, sourceID int64, channels []CatalogChannel, listed *Tally, at time.Time) (CatalogChanges, error) {
	var ch CatalogChanges
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		ch, err = s.applyCatalog(ctx, tx, sourceID, channels, listed, at)
		return err
	})
	if err != nil {
		return CatalogChanges{}, fmt.Errorf("store: catalog of source %d: %w", sourceID, err)
	}
	return ch, nil
}

// applyCatalog is ApplyRead as part of a transaction, which the caller
// rolls back on an error.
func (s *Store) applyCatalog(ctx context.Context, tx *sql.Tx, sourceID int64, channels []CatalogChannel, listed *Tally, at time.Time) (CatalogChanges, error) {
	var ch CatalogChanges
	fail := func(err error) (CatalogChanges, error) { return CatalogChanges{}, err }
	when := formatTime(at)

	brings, err := bringCategories(ctx, tx, sourceID, KindLive, listed.listed, at)
	if err != nil {
		return fail(err)
	}
	leaves := func(c CatalogChannel) bool { return !brings(c.Category) }
	if slices.ContainsFunc(channels, leaves) {
		channels = slices.DeleteFunc(slices.Clone(channels), leaves)
	}
	brought := listed.brought(brings)
	ch.LeftOut = listed.Total() - brought
	ch.Over = max(0, brought-len(channels))

	// Categories, in order of first appearance.
	categories := map[string]int64{}
	for _, c := range channels {
		if c.Category == "" {
			continue
		}
		if _, ok := categories[c.Category]; ok {
			continue
		}
		var id int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO categories (source_id, kind, name, position) VALUES (?, 'live', ?, ?)
			ON CONFLICT (source_id, kind, name) DO UPDATE SET position = excluded.position
			RETURNING id`,
			sourceID, c.Category, len(categories)+1).Scan(&id)
		if err != nil {
			return fail(err)
		}
		categories[c.Category] = id
	}

	known, err := storedChannels(ctx, tx, sourceID)
	if err != nil {
		return fail(err)
	}
	first := len(known) == 0
	if err := followGuideIDs(ctx, tx, known, channels); err != nil {
		return fail(err)
	}

	// Channels stored under the key that another kind of source gives them
	// take their key from this one.
	for _, c := range channels {
		if c.AltKey == "" || c.AltKey == c.IdentityKey || known[c.IdentityKey] != nil || known[c.AltKey] == nil {
			continue
		}
		if err := known.move(ctx, tx, c.AltKey, c.IdentityKey); err != nil {
			return fail(err)
		}
	}

	// Stream addresses are sealed (D46); stream_url is for those that older
	// versions left unsealed. So is how a channel plays its archive, which
	// can hold the provider's login (D82).
	upsert, err := tx.PrepareContext(ctx, `
		INSERT INTO channels (source_id, identity_key, name, number, logo, category_id, xmltv_id,
			stream_url, stream_secret, archive_days, catchup_secret, adult, radio, position, listed_at, missing_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, NULL)
		ON CONFLICT (source_id, identity_key) DO UPDATE SET
			name = excluded.name,
			number = excluded.number,
			logo = excluded.logo,
			category_id = excluded.category_id,
			xmltv_id = excluded.xmltv_id,
			stream_url = '',
			stream_secret = excluded.stream_secret,
			archive_days = excluded.archive_days,
			catchup_secret = excluded.catchup_secret,
			adult = excluded.adult,
			radio = excluded.radio,
			position = excluded.position,
			listed_at = excluded.listed_at,
			missing_since = NULL`)
	if err != nil {
		return fail(err)
	}
	defer upsert.Close()
	back := 0 // those that an earlier read had missed
	for i, c := range channels {
		var category any
		if id, ok := categories[c.Category]; ok {
			category = id
		}
		sealed, err := s.seal(streamContext(sourceID), c.StreamURL)
		if err != nil {
			return fail(err)
		}
		var catchupSealed any
		if c.Catchup.Mode != "" {
			plain, err := json.Marshal(c.Catchup)
			if err != nil {
				return fail(err)
			}
			if catchupSealed, err = s.seal(catchupContext(sourceID), string(plain)); err != nil {
				return fail(err)
			}
		}
		if _, err := upsert.ExecContext(ctx, sourceID, c.IdentityKey, c.Name, c.Number, c.Logo, category,
			c.XMLTVID, sealed, c.ArchiveDays, catchupSealed, c.Adult, c.Radio, i+1, when); err != nil {
			return fail(err)
		}
		if k := known[c.IdentityKey]; k != nil {
			ch.Updated++
			if k.missing && !k.listed {
				back++
			}
		} else {
			ch.Added++
			known[c.IdentityKey] = &storedChannel{}
		}
		known[c.IdentityKey].listed = true
	}

	// Not by listed_at, which two reads in one second have the same.
	missing, err := tx.PrepareContext(ctx, "UPDATE channels SET missing_since = ? WHERE id = ?")
	if err != nil {
		return fail(err)
	}
	defer missing.Close()
	for _, c := range known {
		if c.listed || c.missing {
			continue
		}
		if _, err := missing.ExecContext(ctx, when, c.id); err != nil {
			return fail(err)
		}
		ch.Missing++
	}
	if change := (ListChange{At: at, New: ch.Added + back, Gone: ch.Missing}); !first && change.any() {
		if _, err := tx.ExecContext(ctx, "UPDATE sources SET changed_at = ?, changed_new = ?, changed_gone = ? WHERE id = ?",
			when, change.New, change.Gone, sourceID); err != nil {
			return fail(err)
		}
	}
	res, err := tx.ExecContext(ctx, `
		DELETE FROM channels
		WHERE source_id = ? AND missing_since IS NOT NULL AND missing_since < ?`,
		sourceID, formatTime(at.Add(-MissingGrace)))
	if err != nil {
		return fail(err)
	}
	if ch.Purged, err = rowsAffected(res); err != nil {
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM categories
		WHERE source_id = ? AND NOT EXISTS (SELECT 1 FROM channels WHERE category_id = categories.id)`,
		sourceID); err != nil {
		return fail(err)
	}

	lineups, err := lineupIDs(ctx, tx)
	if err != nil {
		return fail(err)
	}
	for _, lineupID := range lineups {
		if err := groupCategories(ctx, tx, lineupID, sourceID); err != nil {
			return fail(err)
		}
		if err := numberChannels(ctx, tx, lineupID, sourceID, false); err != nil {
			return fail(err)
		}
		if err := applyRules(ctx, tx, lineupID); err != nil {
			return fail(err)
		}
	}
	return ch, nil
}

// storedChannel is a channel of a source as the refresh before left it.
type storedChannel struct {
	id             int64
	name, category string // as the source gave them
	guideID        string // the same
	missing        bool   // the source did not list it
	listed         bool   // this refresh lists it
}

// channelsByKey are a source's stored channels, by their identity keys.
type channelsByKey map[string]*storedChannel

func storedChannels(ctx context.Context, tx *sql.Tx, sourceID int64) (channelsByKey, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT c.identity_key, c.id, c.name, COALESCE(g.name, ''), c.xmltv_id, c.missing_since IS NOT NULL
		FROM channels c LEFT JOIN categories g ON g.id = c.category_id
		WHERE c.source_id = ?`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := channelsByKey{}
	for rows.Next() {
		var key string
		var c storedChannel
		if err := rows.Scan(&key, &c.id, &c.name, &c.category, &c.guideID, &c.missing); err != nil {
			return nil, err
		}
		out[key] = &c
	}
	return out, rows.Err()
}

// move gives the channel stored under one key another, which no channel
// has.
func (k channelsByKey) move(ctx context.Context, tx *sql.Tx, from, to string) error {
	c := k[from]
	if _, err := tx.ExecContext(ctx, "UPDATE channels SET identity_key = ? WHERE id = ?", to, c.id); err != nil {
		return err
	}
	delete(k, from)
	k[to] = c
	return nil
}

// replace is move for a key that a channel can have, one that the source
// no longer lists: that channel gives it up, for its name's and group's,
// under which it is found again if it comes back.
func (k channelsByKey) replace(ctx context.Context, tx *sql.Tx, from, to string) error {
	if old := k[to]; old != nil {
		aside := NameKey(old.name, old.category)
		if k[aside] != nil {
			aside = "old:" + strconv.FormatInt(old.id, 10)
		}
		if err := k.move(ctx, tx, to, aside); err != nil {
			return err
		}
	}
	return k.move(ctx, tx, from, to)
}

// followGuideIDs gives the stored channels of a playlist the keys that the
// refresh has for them, where those changed only because another channel
// came to have the same guide ID, or no longer has it. The channels then
// keep their IDs, and with them their numbers, edits, locks and favourites.
func followGuideIDs(ctx context.Context, tx *sql.Tx, known channelsByKey, channels []CatalogChannel) error {
	listed := make(map[string]bool, len(channels))
	shared := map[string][]CatalogChannel{}
	for _, c := range channels {
		listed[c.IdentityKey] = true
		if c.SharedKey != "" {
			shared[c.SharedKey] = append(shared[c.SharedKey], c)
		}
	}
	// A guide ID that one channel has alone now: the channel was stored by
	// its name. One of another name that is stored under the guide ID, but
	// is no longer listed, had it before; one of its own name is the
	// channel itself, back with its guide ID.
	repeats := known.repeats()
	for _, c := range channels {
		if c.NameKey == "" {
			continue
		}
		if old := known[c.IdentityKey]; old != nil &&
			(!old.missing || NameKey(old.name, old.category) == NameKey(c.Name, c.Category)) {
			continue
		}
		if key := known.storedByName(c, repeats[c.NameKey], listed); key != "" {
			if err := known.replace(ctx, tx, key, c.IdentityKey); err != nil {
				return err
			}
		}
	}
	// A guide ID that several channels have now: the channel stored under
	// it is the one of them with its name.
	for _, c := range channels {
		sharing, old := shared[c.SharedKey], known[c.SharedKey]
		if sharing == nil || old == nil {
			continue
		}
		delete(shared, c.SharedKey)
		same := namedAs(sharing, old)
		if same == nil {
			continue
		}
		if now := known[same.IdentityKey]; now == nil || now.missing && !old.missing {
			if err := known.replace(ctx, tx, c.SharedKey, same.IdentityKey); err != nil {
				return err
			}
		}
	}
	return nil
}

// repeats returns the keys of the channels that share a name and group with
// another, by the key without their running number.
func (k channelsByKey) repeats() map[string][]string {
	out := map[string][]string{}
	for key := range k {
		if i := strings.LastIndexByte(key, '#'); i > 0 && strings.HasPrefix(key, nameKeyPrefix) {
			if _, err := strconv.Atoi(key[i+1:]); err == nil {
				out[key[:i]] = append(out[key[:i]], key)
			}
		}
	}
	for _, keys := range out {
		slices.Sort(keys)
	}
	return out
}

// storedByName returns the key by its name that a channel is stored under
// which has a guide ID of its own now, or "": of the stored channels with
// its name and group that are not listed by it, one that had the same guide
// ID, or else one that had none.
func (k channelsByKey) storedByName(c CatalogChannel, repeats []string, listed map[string]bool) string {
	for _, key := range append([]string{c.NameKey}, repeats...) {
		if old := k[key]; old != nil && !listed[key] && old.guideID == c.XMLTVID {
			return key
		}
	}
	if old := k[c.NameKey]; old != nil && !listed[c.NameKey] && old.guideID == "" {
		return c.NameKey
	}
	return ""
}

// namedAs returns the first of channels that has a stored channel's name,
// one in its category before one in another, or nil if none has.
func namedAs(channels []CatalogChannel, stored *storedChannel) *CatalogChannel {
	var found *CatalogChannel
	for i, c := range channels {
		if foldSpace(c.Name) != foldSpace(stored.name) {
			continue
		}
		if c.Category == stored.category {
			return &channels[i]
		}
		if found == nil {
			found = &channels[i]
		}
	}
	return found
}

// NameKey returns the identity key of a playlist's channel that has no
// guide ID of its own: its name and its group, whatever their case and
// white space.
func NameKey(name, group string) string {
	return nameKeyPrefix + foldSpace(name) + "|" + foldSpace(group)
}

// nameKeyPrefix starts every key that NameKey returns.
const nameKeyPrefix = "name:"

// foldSpace lower-cases s and collapses its white space.
func foldSpace(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// liveTally counts channels by their categories; those without one are in
// the one whose key is "".
func liveTally(channels []CatalogChannel) *Tally {
	t := &Tally{}
	for _, c := range channels {
		t.Count(c.Category)
	}
	return t
}

// Numbering (D40, D47). A channel that its source lists wants a number: its
// place in the playlist, counting from 1, or the number the playlist gives it
// (tvg-chno), by the source's numbers setting. It gets that number unless a
// listed channel holds it already, or the administrator has pinned it to
// another channel. A channel the source no longer lists, kept for
// MissingGrace, gives its number up to a listed channel that wants it, unless
// the number is pinned; its entry keeps its edits, without a number, and gets
// one again when the channel comes back. A channel that wants no number, or
// cannot have the one it wants, goes after the highest number in the lineup,
// or takes the lowest free one once the highest that a channel can have is
// taken.
// Renumbering never moves a pinned number.

// renumberOffset moves the entries being numbered again out of the way, so
// that no number is held twice meanwhile. Real numbers stay below it.
const renumberOffset = 1_000_000

// MaxNumber is the highest number a channel can have.
const MaxNumber = renumberOffset - 1

// freeNumber returns the first number from from on that is not taken, or the
// lowest that is not if those up to MaxNumber all are.
func freeNumber(from int, taken func(int) bool) (int, error) {
	for n := from; n <= MaxNumber; n++ {
		if !taken(n) {
			return n, nil
		}
	}
	for n := 1; n < from; n++ {
		if !taken(n) {
			return n, nil
		}
	}
	return 0, errors.New("every channel number is taken")
}

// numberChannels numbers the listed channels of a source in a lineup, in the
// order of the playlist. Without renumber, it numbers only the channels that
// have no entry yet, or an entry without a number, or one with a number past
// MaxNumber, which older versions could give. With renumber, it numbers
// every listed channel again whose number is not pinned, keeping its entry,
// and takes the numbers of the source's missing channels that are not pinned.
//
// A lineup of its own groups (D136) numbers only the channels that it
// holds, each after the highest number it has, whatever the source's
// numbers say, and never numbers again; an entry that it no longer holds
// gives its number up as a missing channel's does. An entry in a group
// with a first number (D137) is numbered by numberGroups instead.
func numberChannels(ctx context.Context, tx *sql.Tx, lineupID, sourceID int64, renumber bool) error {
	var numbers string
	if err := tx.QueryRowContext(ctx, "SELECT numbers FROM sources WHERE id = ?", sourceID).Scan(&numbers); err != nil {
		return err
	}
	var own bool
	if err := tx.QueryRowContext(ctx, "SELECT own_groups FROM lineups WHERE id = ?", lineupID).Scan(&own); err != nil {
		return err
	}
	renumber = renumber && !own
	if own {
		// A lineup of its own groups numbers only what it holds (D136): an
		// entry that it no longer holds gives its number up, unless the
		// number was set by hand or by a rule, and keeps its edits.
		if _, err := tx.ExecContext(ctx, `
			UPDATE lineup_entries SET number = NULL WHERE id IN (
				SELECT e.id FROM lineup_entries e JOIN channels c ON c.id = e.channel_id`+takenJoins+`
				WHERE e.lineup_id = ? AND c.source_id = ? AND e.number IS NOT NULL AND e.pinned = 0 AND e.rule_pinned = 0
					AND NOT `+takenEntry+`)`,
			lineupID, sourceID); err != nil {
			return err
		}
	}
	if renumber {
		// A group's first number (D137) keeps the numbers that it gave.
		if _, err := tx.ExecContext(ctx, `
			UPDATE lineup_entries SET number = NULL
			WHERE lineup_id = ? AND pinned = 0 AND rule_pinned = 0 AND numbered_in IS NULL AND channel_id IN (
				SELECT id FROM channels WHERE source_id = ? AND missing_since IS NOT NULL)`,
			lineupID, sourceID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE lineup_entries SET number = number + ?
			WHERE lineup_id = ? AND pinned = 0 AND rule_pinned = 0 AND numbered_in IS NULL AND number IS NOT NULL AND channel_id IN (
				SELECT id FROM channels WHERE source_id = ? AND missing_since IS NULL)`,
			renumberOffset, lineupID, sourceID); err != nil {
			return err
		}
	}

	// The numbers held in the lineup, apart from those being numbered again.
	type holder struct {
		entryID int64
		missing bool
		pinned  bool
	}
	held := map[int]holder{}
	highest := 0
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.number, c.missing_since IS NOT NULL OR NOT `+takenEntry+`, e.pinned OR e.rule_pinned
		FROM lineup_entries e JOIN channels c ON c.id = e.channel_id`+takenJoins+`
		WHERE e.lineup_id = ? AND e.number < ?`,
		lineupID, renumberOffset)
	if err != nil {
		return err
	}
	for rows.Next() {
		var h holder
		var n int
		if err := rows.Scan(&h.entryID, &n, &h.missing, &h.pinned); err != nil {
			rows.Close()
			return err
		}
		held[n] = h
		highest = max(highest, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	type candidate struct {
		channelID int64
		entryID   int64 // 0 for a channel without an entry
		wants     int   // 0 for none
	}
	var cands []candidate
	rows, err = tx.QueryContext(ctx, `
		SELECT c.id, COALESCE(e.id, 0), c.number, c.position, ng.numbers_from IS NOT NULL
		FROM channels c
		LEFT JOIN lineup_entries e ON e.channel_id = c.id AND e.lineup_id = ?
		LEFT JOIN categories k ON k.id = c.category_id
		LEFT JOIN lineup_categories m ON m.lineup_id = ? AND m.source_id = c.source_id AND m.category = COALESCE(k.name, '')
		LEFT JOIN lineup_groups ng ON ng.id = COALESCE(e.group_id, e.rule_group_id, m.group_id)
		WHERE c.source_id = ? AND c.missing_since IS NULL AND c.moved_to IS NULL AND COALESCE(e.pinned, 0) = 0
			AND COALESCE(e.rule_pinned, 0) = 0
			AND (? OR e.id IS NULL OR e.number IS NULL OR e.number > ?)
			AND (? = 0 OR m.group_id IS NOT NULL OR e.group_id IS NOT NULL)
			AND (e.id IS NULL OR ng.numbers_from IS NULL)
		ORDER BY c.position`,
		lineupID, lineupID, sourceID, renumber, MaxNumber, own)
	if err != nil {
		return err
	}
	for rows.Next() {
		var c candidate
		var wanted, position int
		var grouped bool
		if err := rows.Scan(&c.channelID, &c.entryID, &wanted, &position, &grouped); err != nil {
			rows.Close()
			return err
		}
		c.wants = wanted
		switch {
		case own, grouped:
			// A group's first number numbers it (D137), once it has an
			// entry; meanwhile it takes no number that another wants.
			c.wants = 0
		case numbers == NumbersPlaylist:
			c.wants = position
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// Channels that can have the number they want come first, so that a
	// channel without one cannot take a number that a later channel wants.
	assigned := make([]int, len(cands))
	var evicted []int64
	for i, c := range cands {
		h, taken := held[c.wants]
		if c.wants <= 0 || c.wants > MaxNumber || (taken && (!h.missing || h.pinned)) {
			continue
		}
		if taken {
			evicted = append(evicted, h.entryID)
		}
		held[c.wants] = holder{entryID: c.entryID}
		assigned[i] = c.wants
		highest = max(highest, c.wants)
	}
	next := highest + 1
	for i := range cands {
		if assigned[i] != 0 {
			continue
		}
		n, err := freeNumber(next, func(n int) bool { _, taken := held[n]; return taken })
		if err != nil {
			return err
		}
		assigned[i] = n
		held[n] = holder{entryID: cands[i].entryID}
		next = n + 1
	}

	// An entry that gives its number up keeps its edits.
	for _, id := range evicted {
		if _, err := tx.ExecContext(ctx, "UPDATE lineup_entries SET number = NULL WHERE id = ?", id); err != nil {
			return err
		}
	}
	insert, err := tx.PrepareContext(ctx, "INSERT INTO lineup_entries (lineup_id, channel_id, number) VALUES (?, ?, ?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	update, err := tx.PrepareContext(ctx, "UPDATE lineup_entries SET number = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer update.Close()
	for i, c := range cands {
		if c.entryID != 0 {
			_, err = update.ExecContext(ctx, assigned[i], c.entryID)
		} else {
			_, err = insert.ExecContext(ctx, lineupID, c.channelID, assigned[i])
		}
		if err != nil {
			return err
		}
	}
	if own {
		// It has an entry, without a number, for each channel that it does
		// not hold, so that favourites and edits have somewhere to stay
		// until a group takes the channel.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO lineup_entries (lineup_id, channel_id)
			SELECT ?, c.id FROM channels c
			WHERE c.source_id = ? AND c.missing_since IS NULL AND c.moved_to IS NULL
				AND NOT EXISTS (SELECT 1 FROM lineup_entries e WHERE e.lineup_id = ? AND e.channel_id = c.id)`,
			lineupID, sourceID, lineupID); err != nil {
			return err
		}
	}
	return nil
}

// groupCategories puts each live category of a source that has no group in
// the lineup yet into the group of its name, making one if there is none,
// hidden if the source makes new categories start hidden (D47). It then
// removes the groups that Overscan made and that have nothing in them. A
// lineup of its own groups takes only what its groups name (D136), so it
// gets no group of a category's own.
func groupCategories(ctx context.Context, tx *sql.Tx, lineupID, sourceID int64) error {
	var hidden, own bool
	if err := tx.QueryRowContext(ctx, "SELECT new_categories_hidden FROM sources WHERE id = ?", sourceID).Scan(&hidden); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT own_groups FROM lineups WHERE id = ?", lineupID).Scan(&own); err != nil {
		return err
	}
	if own {
		return removeEmptyGroups(ctx, tx, lineupID)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT k.name FROM categories k
		WHERE k.source_id = ? AND k.kind = 'live' AND NOT EXISTS (
			SELECT 1 FROM lineup_categories m
			WHERE m.lineup_id = ? AND m.source_id = k.source_id AND m.category = k.name)
		ORDER BY k.position`,
		sourceID, lineupID)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range names {
		var groupID int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO lineup_groups (lineup_id, name, hidden) VALUES (?, ?, ?)
			ON CONFLICT (lineup_id, name) DO UPDATE SET name = excluded.name
			RETURNING id`,
			lineupID, name, hidden).Scan(&groupID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO lineup_categories (lineup_id, source_id, category, group_id) VALUES (?, ?, ?, ?)",
			lineupID, sourceID, name, groupID); err != nil {
			return err
		}
	}
	return removeEmptyGroups(ctx, tx, lineupID)
}

// removeEmptyGroups removes the groups of a lineup that Overscan made, that
// the administrator has not changed, and that hold no category that exists
// and no channel moved there, by hand or by a rule.
func removeEmptyGroups(ctx context.Context, tx *sql.Tx, lineupID int64) error {
	_, err := tx.ExecContext(ctx, `
		DELETE FROM lineup_groups
		WHERE lineup_id = ? AND edited = 0
			AND NOT EXISTS (
				SELECT 1 FROM lineup_categories m
				JOIN categories k ON k.source_id = m.source_id AND k.kind = 'live' AND k.name = m.category
				WHERE m.group_id = lineup_groups.id)
			AND NOT EXISTS (SELECT 1 FROM lineup_entries e WHERE e.group_id = lineup_groups.id)
			AND NOT EXISTS (SELECT 1 FROM lineup_entries e WHERE e.rule_group_id = lineup_groups.id)`,
		lineupID)
	return err
}

func rowsAffected(res sql.Result) (int, error) {
	n, err := res.RowsAffected()
	return int(n), err
}

// LineupChannel is a channel as a lineup shows it, with the administrator's
// edits (D47). It carries no stream address: devices never get one from the
// catalog.
type LineupChannel struct {
	EntryID   int64
	ChannelID int64
	SourceID  int64
	Number    int
	Name      string
	Logo      string // the source's logo address, "" if none
	GroupID   int64  // 0 if none
	Group     string // "" if none
	XMLTVID   string
	// ArchiveDays is how many days back devices can play the channel's
	// past programmes from its source's archive (D81): 0 for a channel
	// without one, or whose archive Overscan cannot play.
	ArchiveDays int
	Locked      bool // it, or its group, needs the parental PIN (D55)
	Radio       bool // it is a radio station (D87)
}

// lineupEntryJoins joins a lineup entry e to its channel c, the channel's
// source s, its category k and the entry's group g: the one the
// administrator moved it to, else the one a rule moved it to (D107), else
// its category's (D47).
const lineupEntryJoins = `
		FROM lineup_entries e
		JOIN channels c ON c.id = e.channel_id
		JOIN sources s ON s.id = c.source_id
		LEFT JOIN categories k ON k.id = c.category_id
		LEFT JOIN lineup_categories m ON m.lineup_id = e.lineup_id AND m.source_id = c.source_id AND m.category = COALESCE(k.name, '')
		LEFT JOIN lineup_groups g ON g.id = COALESCE(e.group_id, e.rule_group_id, m.group_id)
		LEFT JOIN channel_health hh ON hh.channel_id = c.id`

// takenJoins joins an entry e's channel c to its category k and the
// lineup's group of it m, for takenEntry.
const takenJoins = `
		LEFT JOIN categories k ON k.id = c.category_id
		LEFT JOIN lineup_categories m ON m.lineup_id = e.lineup_id AND m.source_id = c.source_id AND m.category = COALESCE(k.name, '')`

// takenEntry is true of an entry e, of channel c in category k with the
// lineup's group of it m, that its lineup holds: every one of a lineup
// that takes every category, and of a lineup of its own groups (D136), one
// whose category a group takes, or that the administrator moved into a
// group. A lineup of its own groups keeps the entries of the others, with
// their edits, for when a group takes their category again.
const takenEntry = `(m.group_id IS NOT NULL OR e.group_id IS NOT NULL
			OR NOT EXISTS (SELECT 1 FROM lineups tl WHERE tl.id = e.lineup_id AND tl.own_groups = 1))`

// archiveDaysSQL is the days back that devices can play a channel's past
// programmes from its source's archive (D81, D82, D84): those its source
// keeps, for a channel of an Xtream server or a Stalker portal, or of a
// playlist that says how to play them; 0 otherwise.
const archiveDaysSQL = `(CASE WHEN s.type IN ('` + source.TypeXtream + `', '` + source.TypeStalker + `')
		OR c.catchup_secret IS NOT NULL THEN c.archive_days ELSE 0 END)`

// lockedEntry is true of an entry that needs the parental PIN: it or its
// group is locked (D55), its source marks its channel for adults, which
// the setting says to lock (D86), or its channel is one of the household's
// own that plays something locked (D161).
const lockedEntry = `(e.locked = 1 OR COALESCE(g.locked, 0) = 1 OR c.adult = 1 AND ` + adultMarksSQL + ` = '` + AdultLock + `' OR ` +
	ownLockedSQL + `)`

// entryName is an entry's name: the administrator's, else a rule's (D107),
// else its channel's; entryLogo its logo's address: the administrator's,
// "" for none, else a rule's, else its channel's own or its guide's, as
// D141 says, "" if none.
const (
	entryName = `COALESCE(e.name, e.rule_name, c.name)`
	entryLogo = `COALESCE(e.logo, e.rule_logo, ` + anyLogoSQL + `, '')`
)

// shownEntry is true of an entry that devices see: numbered, not hidden on
// its own, by a rule (D107) or by its group, for a channel that its source
// still lists, from an enabled source, not one that its source marks for
// adults, which the setting says to hide (D86), held by its lineup (D136),
// and not hidden until its channel plays again (D138). seenEntry is the same
// but for that last one.
const (
	seenEntry = `e.number IS NOT NULL AND COALESCE(e.hidden, e.rule_hidden, g.hidden, 0) = 0
		AND c.missing_since IS NULL AND s.enabled = 1
		AND NOT (c.adult = 1 AND ` + adultMarksSQL + ` = '` + AdultHide + `') AND ` + takenEntry
	shownEntry = seenEntry + ` AND NOT ` + heldChannel
)

// LineupChannels returns what a lineup shows, by number.
func (s *Store) LineupChannels(ctx context.Context, lineupID int64) ([]LineupChannel, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, c.id, c.source_id, e.number, `+entryName+`, `+entryLogo+`, COALESCE(g.id, 0), COALESCE(g.name, ''),
			c.xmltv_id, `+archiveDaysSQL+`, `+lockedEntry+`, c.radio`+lineupEntryJoins+`
		WHERE e.lineup_id = ? AND `+shownEntry+`
		ORDER BY e.number`,
		lineupID)
	if err != nil {
		return nil, fmt.Errorf("store: lineup %d: %w", lineupID, err)
	}
	defer rows.Close()
	var out []LineupChannel
	for rows.Next() {
		var c LineupChannel
		if err := rows.Scan(&c.EntryID, &c.ChannelID, &c.SourceID, &c.Number, &c.Name, &c.Logo, &c.GroupID, &c.Group,
			&c.XMLTVID, &c.ArchiveDays, &c.Locked, &c.Radio); err != nil {
			return nil, fmt.Errorf("store: lineup %d: %w", lineupID, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: lineup %d: %w", lineupID, err)
	}
	return out, nil
}

// RadioStations counts the radio stations that enabled sources list (D87).
func (s *Store) RadioStations(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM channels c JOIN sources s ON s.id = c.source_id
		WHERE c.radio = 1 AND s.enabled = 1 AND c.missing_since IS NULL`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: radio stations: %w", err)
	}
	return n, nil
}

// PlayableEntry is what the stream hub needs to play a lineup entry. It
// holds the stream address, with any credentials in it, so it never goes to
// a device.
type PlayableEntry struct {
	EntryID   int64
	LineupID  int64
	ChannelID int64
	SourceID  int64
	Name      string
	StreamURL string
	Locked    bool // it needs the parental PIN (D55)
	Repair    bool // its stream goes through ffmpeg: its own switch says so, or else the default does (D57, D58)
	RepairHLS bool // the server repairs HLS streams too, made into one continuous stream (D61)
	Radio     bool // a radio station (D87)
	// Transcode is whether its stream is transcoded (D147): its channel's
	// own setting, else its group's, else live TV's; TranscodeBy says
	// which, "" when none says anything.
	Transcode   Transcode
	TranscodeBy string
	// Backups are the streams that the hub tries in turn when the entry's
	// own cannot start (D109): the entry with another channel's stream.
	Backups []PlayableEntry
	// Unread are its backups whose address cannot be read, as after the key
	// file is lost, until their source is given its address again (D46).
	// The entry plays without them.
	Unread []UnreadBackup

	// groupTranscode and liveTranscode are its group's and live TV's
	// settings, which its backups' channels follow too.
	groupTranscode, liveTranscode sql.NullString
}

// UnreadBackup is a backup whose stream's address cannot be read.
type UnreadBackup struct {
	SourceID int64
	Err      error
}

// PlayableEntry returns the lineup entry with the given ID if a device may
// play it: devices see it in its lineup. Otherwise it returns ErrNotFound.
func (s *Store) PlayableEntry(ctx context.Context, entryID int64) (PlayableEntry, error) {
	return s.playableEntry(ctx, entryID, shownEntry)
}

// WatchableEntry returns the lineup entry with the given ID for the
// administrator to watch in the admin (D201), whether or not devices see it:
// one that is hidden, or that waits to play again, is one to look at. Its
// source must be in use. Otherwise it returns ErrNotFound.
func (s *Store) WatchableEntry(ctx context.Context, entryID int64) (PlayableEntry, error) {
	return s.playableEntry(ctx, entryID, "s.enabled = 1")
}

// playableEntry returns the lineup entry with the given ID where the
// condition where holds, and otherwise ErrNotFound.
func (s *Store) playableEntry(ctx context.Context, entryID int64, where string) (PlayableEntry, error) {
	var p PlayableEntry
	var sealed, sourceSealed []byte
	var sourceName, sourceType string
	var own sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT e.id, e.lineup_id, c.id, c.source_id, `+entryName+`, c.stream_url, c.stream_secret,
			s.name, s.type, (SELECT secret FROM source_secrets WHERE source_id = s.id), `+lockedEntry+`, COALESCE(c.repair, `+repairDefaultSQL+`), `+repairHLSSQL+`, c.radio,
			c.transcode, g.transcode, `+liveTranscodeSQL+
		lineupEntryJoins+`
		WHERE e.id = ? AND `+where,
		entryID).Scan(&p.EntryID, &p.LineupID, &p.ChannelID, &p.SourceID, &p.Name, &p.StreamURL, &sealed,
		&sourceName, &sourceType, &sourceSealed, &p.Locked, &p.Repair, &p.RepairHLS, &p.Radio,
		&own, &p.groupTranscode, &p.liveTranscode)
	p.Transcode, p.TranscodeBy = resolveTranscode(own, p.groupTranscode, p.liveTranscode)
	if errors.Is(err, sql.ErrNoRows) {
		return PlayableEntry{}, ErrNotFound
	}
	if err == nil {
		p.StreamURL, err = s.streamAddress(p.SourceID, p.StreamURL, sealed, sourceName, sourceType, sourceSealed)
	}
	if err == nil {
		p.Backups, p.Unread, err = s.playableBackups(ctx, p)
	}
	if err != nil {
		return PlayableEntry{}, fmt.Errorf("store: lineup entry %d: %w", entryID, err)
	}
	return p, nil
}

// streamAddress returns the address that plays a channel's stream: as it
// was stored, opened if it was sealed (D46), and for an Xtream source made
// now from the source's login (D50).
func (s *Store) streamAddress(sourceID int64, plain string, sealed []byte, sourceName, sourceType string, sourceSealed []byte) (string, error) {
	address := plain
	var err error
	if sealed != nil {
		if address, err = s.open(streamContext(sourceID), sealed); err != nil {
			return "", err
		}
	}
	if sourceType != source.TypeXtream {
		return address, nil
	}
	if sourceSealed == nil {
		return "", ErrNoAddress
	}
	secret, err := s.openSource(sourceID, sourceSealed)
	if err != nil {
		return "", err
	}
	settings := source.Settings{Name: sourceName, Type: sourceType, URL: secret.URL,
		Username: secret.Username, Password: secret.Password}
	return settings.StreamURL(address)
}

// StreamsByKey returns the stream addresses, or for an Xtream source the
// references, of a source's channels by their identity keys, leaving out
// keys that start with except. They can hold credentials, so they never go
// to a device or a log.
func (s *Store) StreamsByKey(ctx context.Context, sourceID int64, except string) (map[string]string, error) {
	fail := func(err error) (map[string]string, error) {
		return nil, fmt.Errorf("store: streams of source %d: %w", sourceID, err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT identity_key, stream_url, stream_secret FROM channels
		WHERE source_id = ? AND substr(identity_key, 1, length(?)) <> ?`, sourceID, except, except)
	if err != nil {
		return fail(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, plain string
		var sealed []byte
		if err := rows.Scan(&key, &plain, &sealed); err != nil {
			return fail(err)
		}
		if sealed != nil {
			if plain, err = s.open(streamContext(sourceID), sealed); err != nil {
				return fail(err)
			}
		}
		out[key] = plain
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return out, nil
}

// streamContext is the context that a channel's stream address is sealed
// for: its source.
func streamContext(sourceID int64) string {
	return "stream-url/" + strconv.FormatInt(sourceID, 10)
}

// catchupContext is the context that how a playlist's channel plays its
// archive is sealed for: its source.
func catchupContext(sourceID int64) string {
	return "catchup/" + strconv.FormatInt(sourceID, 10)
}

// SealStreamURLs seals the stream addresses that older versions stored as
// they were (D46), and returns how many it sealed.
func (s *Store) SealStreamURLs(ctx context.Context) (int, error) {
	fail := func(err error) (int, error) { return 0, fmt.Errorf("store: seal stream addresses: %w", err) }
	if s.box.Load() == nil {
		return fail(ErrNoKey)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	type plain struct {
		id, sourceID int64
		url          string
	}
	var todo []plain
	rows, err := tx.QueryContext(ctx, "SELECT id, source_id, stream_url FROM channels WHERE stream_url <> ''")
	if err != nil {
		return fail(err)
	}
	for rows.Next() {
		var p plain
		if err := rows.Scan(&p.id, &p.sourceID, &p.url); err != nil {
			rows.Close()
			return fail(err)
		}
		todo = append(todo, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	update, err := tx.PrepareContext(ctx, "UPDATE channels SET stream_secret = ?, stream_url = '' WHERE id = ?")
	if err != nil {
		return fail(err)
	}
	defer update.Close()
	for _, p := range todo {
		sealed, err := s.seal(streamContext(p.sourceID), p.url)
		if err != nil {
			return fail(err)
		}
		if _, err := update.ExecContext(ctx, sealed, p.id); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	if len(todo) > 0 {
		// SQLite leaves what it replaces in the file's free space, and the
		// write-ahead log keeps older copies of pages: rewrite the file, and
		// empty the log, so that no address stays readable there.
		if _, err := s.db.ExecContext(ctx, "VACUUM"); err != nil {
			return fail(err)
		}
		var busy, frames, done int
		if err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil {
			return fail(err)
		}
		if busy != 0 {
			return fail(errors.New("the write-ahead log is in use and cannot be emptied"))
		}
	}
	return len(todo), nil
}

// StreamsSealedElsewhere counts, by source name, the channels whose stream
// address was sealed with another key than the store's: they cannot play
// until their source is read again.
func (s *Store) StreamsSealedElsewhere(ctx context.Context) (map[string]int, error) {
	box := s.box.Load()
	if box == nil {
		return nil, fmt.Errorf("store: stream addresses: %w", ErrNoKey)
	}
	// A sealed value starts with a version byte and its key's ID (secrets).
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.name, count(*) FROM channels c JOIN sources s ON s.id = c.source_id
		WHERE c.stream_secret IS NOT NULL AND substr(c.stream_secret, 2, ?) <> ?
		GROUP BY s.name`,
		len(box.KeyID()), box.KeyID())
	if err != nil {
		return nil, fmt.Errorf("store: stream addresses: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, fmt.Errorf("store: stream addresses: %w", err)
		}
		out[name] = n
	}
	return out, rows.Err()
}
