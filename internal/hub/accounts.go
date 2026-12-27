// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"errors"
	"net/http"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Each account may have a limit on the streams that its devices and
// players play at once (D102). The hub counts them as it counts a source's
// connections (D36): a device that starts a new stream while its account is
// at its limit replaces its own oldest stream, and another device's stream
// is never cut off, so the new one is refused. A screen on a shared tuner
// counts as a stream of its own, though it takes no connection of its own
// (D93): the limit is on what the account's people watch, not on what the
// source sends. Recordings show their box's account but count against no
// account's limit, and a check of a channel (CheckDevice)
// plays as no account.

// CheckDevice is the device ID that a check of a channel plays as
// ("overscan debug channel"), in a hub of the command's own. No device of
// the store has it, and the server itself gives no links for it.
const CheckDevice int64 = 0

// errNoViewer is why a link of a player plays nothing once the hub has
// forgotten the player that it was given to: the hub can no longer tell
// whose account its streams count against, or which sources they may come
// from, so the link fails closed. The player asks its output again.
var errNoViewer = errors.New("hub: the player that the link was given to is no longer known")

// viewer returns the account that a device's streams count against, and
// that account's limit of streams at once, 0 for none. It reports false
// for a player that the hub has forgotten, and for a box that is not
// approved, or whose account cannot be told: their streams must not play as
// no account's.
func (h *Hub) viewer(ctx context.Context, deviceID int64) (account int64, limit int, ok bool) {
	account, limit, ok, err := h.lookUpViewer(ctx, deviceID)
	switch {
	case err == nil:
	case IsPlayer(deviceID):
		h.log.Error("cannot look up an account's limit of streams", "account", account, "error", err)
	case deviceID < 0:
		h.log.Error("cannot look up a recording's account", "recording", -deviceID, "error", err)
	default:
		h.log.Error("cannot look up a device's account; its streams do not play until it can be told",
			"device", deviceID, "error", err)
		ok = false
	}
	return account, limit, ok
}

// lookUpViewer does viewer's work without its log, and returns the store's
// error besides: what it returns with one is not what the store holds.
func (h *Hub) lookUpViewer(ctx context.Context, deviceID int64) (account int64, limit int, ok bool, err error) {
	switch {
	case deviceID == CheckDevice:
		return 0, 0, true, nil
	case IsPlayer(deviceID):
		p, ok := h.PlayerOf(deviceID)
		if !ok {
			return 0, 0, false, nil
		}
		if p.AccountID == 0 {
			return 0, 0, true, nil // the admin's page (D201)
		}
		limit, err := h.store.AccountStreams(ctx, p.AccountID)
		return p.AccountID, limit, true, err
	case deviceID < 0:
		// A recording plays as a device of its own (D89).
		account, err := h.store.RecordingAccount(ctx, -deviceID)
		return account, 0, true, err
	}
	account, limit, err = h.store.StreamsOf(ctx, deviceID)
	if err != nil {
		return 0, 0, true, err
	}
	// A box that is not approved has no account: it was blocked or removed,
	// and is no one's to stream for. A check of a channel, which plays as
	// no account, is CheckDevice.
	return account, limit, account != 0, nil
}

// sourcesOf returns the sources that the account of a device's streams
// uses (D114), and every source for a device of no account, such as a
// check of a channel. For a player that the hub has forgotten, it fails with
// errNoViewer.
func (h *Hub) sourcesOf(ctx context.Context, deviceID int64) (store.Sources, error) {
	account, _, ok := h.viewer(ctx, deviceID)
	if !ok {
		return store.Sources{}, errNoViewer
	}
	if account == 0 {
		return store.EverySource, nil
	}
	acct, err := h.store.Account(ctx, account)
	if err != nil {
		return store.Sources{}, err
	}
	return acct.Sources, nil
}

// usesSource reports whether a device's account uses a source (D114). If it
// does not, or that cannot be told, it answers and returns false.
func (h *Hub) usesSource(w http.ResponseWriter, r *http.Request, deviceID, sourceID int64, unavailable string) bool {
	u, err := h.sourcesOf(r.Context(), deviceID)
	if err != nil {
		h.sourcesFailed(w, deviceID, err)
		return false
	}
	if !u.Uses(sourceID) {
		http.Error(w, unavailable, http.StatusNotFound)
		return false
	}
	return true
}

// entryFor returns a lineup's entry as a device's account plays it, with
// only the streams of the sources that the account uses (D114). If none is,
// or that cannot be told, it answers and returns false.
func (h *Hub) entryFor(w http.ResponseWriter, r *http.Request, deviceID int64, entry store.PlayableEntry, unavailable string) (store.PlayableEntry, bool) {
	u, err := h.sourcesOf(r.Context(), deviceID)
	if err != nil {
		h.sourcesFailed(w, deviceID, err)
		return entry, false
	}
	mine, err := u.For(entry)
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, unavailable, http.StatusNotFound)
	case err != nil:
		h.log.Error("cannot look up a channel", "channel", entry.Name, "device", deviceID, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
	return mine, err == nil
}

// sourcesFailed answers a request whose device's sources sourcesOf could
// not tell.
func (h *Hub) sourcesFailed(w http.ResponseWriter, deviceID int64, err error) {
	if errors.Is(err, errNoViewer) {
		http.Error(w, "this link has expired; ask for a new one", http.StatusForbidden)
		return
	}
	h.log.Error("cannot look up the sources that a device's account uses", "device", deviceID, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// StopSources ends the streams of an account's devices, players and
// recordings that come from sources it no longer uses (D114), and returns
// how many it ended. A screen of a channel of the household's own comes
// from the built-in source and from the sources of what the channel plays
// (D161), so it ends when the account no longer uses one of them.
func (h *Hub) StopSources(accountID int64, u store.Sources, reason string) int {
	// The sources of the own channels that the account's screens play are
	// read outside the lock.
	h.mu.Lock()
	own := map[int64]bool{}
	for _, s := range h.sessions {
		if id, ok := store.OwnChannelID(s.streamURL); ok && !s.shared && s.deviceID != 0 && s.account == accountID {
			own[id] = false
		}
	}
	h.mu.Unlock()
	for id := range own {
		blocked, err := h.ownBlocked(context.Background(), id, u)
		if err != nil {
			h.log.Error("cannot look up the sources of a channel of the household's own", "error", err)
		}
		own[id] = blocked
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	var stop []*session
	for _, s := range h.sessions {
		if s.shared || s.deviceID == CheckDevice || s.account != accountID {
			continue
		}
		if id, ok := store.OwnChannelID(s.streamURL); !u.Uses(s.sourceID) || ok && own[id] {
			stop = append(stop, s)
		}
	}
	for _, s := range stop {
		h.endScreen(s, reason)
	}
	return len(stop)
}

// StopDevice ends the streams of a box, and returns how many it ended: when
// the administrator blocks, unpairs or removes it, or moves it to another
// account, what it plays stops too.
func (h *Hub) StopDevice(deviceID int64, reason string) int {
	return h.stopDevice(deviceID, reason, func(*session) bool { return true })
}

// stopDevice ends the streams of a box that stale says to end.
func (h *Hub) stopDevice(deviceID int64, reason string, stale func(*session) bool) int {
	if deviceID <= 0 || IsPlayer(deviceID) {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var stop []*session
	for _, s := range h.sessions {
		if s.deviceID == deviceID && !s.shared && stale(s) {
			stop = append(stop, s)
		}
	}
	for _, s := range stop {
		h.endScreen(s, reason)
	}
	return len(stop)
}

// stopUnapproved ends the streams of the boxes that are not approved any
// more, or that belong to another account than the one that their streams
// count against, whoever changed them: the command line changes the
// database of a server that runs, and the hub is told nothing.
func (h *Hub) stopUnapproved(ctx context.Context) {
	type key struct{ device, account int64 }
	h.mu.Lock()
	seen := map[key]bool{}
	for _, s := range h.sessions {
		if !s.shared && s.deviceID > 0 && !IsPlayer(s.deviceID) {
			seen[key{s.deviceID, s.account}] = true
		}
	}
	h.mu.Unlock()
	for k := range seen {
		account, _, err := h.store.StreamsOf(ctx, k.device)
		switch {
		case err != nil:
			h.log.Warn("cannot look up whether a box that plays is still approved", "device", k.device, "error", err)
		case account == 0:
			h.StopDevice(k.device, "the device is no longer approved")
		case account != k.account:
			// What it started since it moved counts against its new
			// account, and plays on.
			h.stopDevice(k.device, "the device moved to another account", func(s *session) bool { return s.account != account })
		}
	}
}

// endScreen ends a stream that the administrator stopped. It needs h.mu.
func (h *Hub) endScreen(s *session, reason string) {
	if s.cut {
		// The player's link of it starts nothing again.
		h.stopCut(s.nonce)
	}
	h.end(s, reason)
}

// ownBlocked reports whether an account that uses u may no longer play a
// channel of the household's own: it does not use one of the sources of
// what the channel plays (D161), or the channel is gone. An error says
// true.
func (h *Hub) ownBlocked(ctx context.Context, id int64, u store.Sources) (bool, error) {
	sources, err := h.store.OwnSources(ctx, id)
	if err != nil {
		return true, err
	}
	for _, src := range sources {
		if !u.Uses(src) {
			return true, nil
		}
	}
	return false, nil
}

// OwnChanged ends what may no longer play a channel of the household's own
// after a change to it, and returns how many screens it ended: every
// screen, and the channel's tuner, once the channel is removed; and the
// screens of the accounts that do not use every source of what it plays
// now (D161).
func (h *Hub) OwnChanged(ctx context.Context, id int64) int {
	_, err := h.store.OwnChannel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		h.mu.Lock()
		defer h.mu.Unlock()
		var stop []*session
		n := 0
		for _, s := range h.sessions {
			if sid, ok := store.OwnChannelID(s.streamURL); ok && sid == id {
				stop = append(stop, s)
				if !s.shared {
					n++
				}
			}
		}
		for _, s := range stop {
			h.endScreen(s, "the channel was removed")
		}
		return n
	}
	if err != nil {
		h.log.Error("cannot look up a channel of the household's own", "channel_id", id, "error", err)
		return 0
	}

	h.mu.Lock()
	accounts := map[int64]bool{}
	for _, s := range h.sessions {
		if sid, ok := store.OwnChannelID(s.streamURL); ok && sid == id && !s.shared && s.deviceID != 0 {
			accounts[s.account] = false
		}
	}
	h.mu.Unlock()
	for account := range accounts {
		u := store.EverySource
		if account != 0 {
			acct, err := h.store.Account(ctx, account)
			if err != nil {
				h.log.Error("cannot look up the sources that an account uses", "account", account, "error", err)
				continue
			}
			u = acct.Sources
		}
		blocked, err := h.ownBlocked(ctx, id, u)
		if err != nil {
			h.log.Error("cannot look up the sources of a channel of the household's own", "channel_id", id, "error", err)
			continue
		}
		accounts[account] = blocked
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	var stop []*session
	for _, s := range h.sessions {
		if sid, ok := store.OwnChannelID(s.streamURL); ok && sid == id && !s.shared && s.deviceID != 0 && accounts[s.account] {
			stop = append(stop, s)
		}
	}
	for _, s := range stop {
		h.endScreen(s, "the channel now plays from a source that the account does not use")
	}
	return len(stop)
}

// counts reports whether s is one of an account's streams now, against the
// account's limit. It needs h.mu.
func (s *session) counts(account int64, now time.Time) bool {
	return account != 0 && s.account == account && s.deviceID > 0 && !s.shared && s.active(now)
}

// accountRoom reports whether an account at the given limit can take a new
// stream for a device, ending the device's own oldest streams of the
// account if it is at its limit. It needs h.mu.
func (h *Hub) accountRoom(account int64, limit int, deviceID int64, now time.Time) bool {
	if account == 0 || limit == 0 || deviceID <= 0 {
		return true
	}
	for {
		count := 0
		var own *session
		for _, o := range h.sessions {
			if !o.counts(account, now) {
				continue
			}
			count++
			if o.deviceID == deviceID && (own == nil || o.started.Before(own.started)) {
				own = o
			}
		}
		if count < limit {
			return true
		}
		if own == nil {
			return false
		}
		h.end(own, "replaced by a new stream from the same device")
	}
}

// accountFull reports whether a device's account plays as many streams as
// it may, besides the device's own, which a new stream of the device would
// replace.
func (h *Hub) accountFull(ctx context.Context, deviceID int64) bool {
	account, limit, ok := h.viewer(ctx, deviceID)
	if !ok || account == 0 || limit == 0 || deviceID <= 0 {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.sweep(now)
	others := 0
	for _, o := range h.sessions {
		if o.counts(account, now) && o.deviceID != deviceID {
			others++
		}
	}
	return others >= limit
}

// AccountStreams returns how many streams an account's devices and players
// play now, as its limit counts them.
func (h *Hub) AccountStreams(accountID int64) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.sweep(now)
	n := 0
	for _, s := range h.sessions {
		if s.counts(accountID, now) {
			n++
		}
	}
	return n
}

// Room says whether a device can start a stream from a source: nil if it
// can, ErrAccountLimit while the device's account plays as many streams as
// it may, or ErrLimit while the source does, and none of the device's own
// streams would make room.
func (h *Hub) Room(ctx context.Context, sourceID, deviceID int64) error {
	if h.accountFull(ctx, deviceID) {
		return ErrAccountLimit
	}
	if !h.Available(sourceID, deviceID) {
		return ErrLimit
	}
	return nil
}

// RoomForChannel says, as Room does, whether a device can start a channel.
// While the shared tuner is on, a channel that a tuner plays takes no new
// connection of its source (D93), though it still counts against the
// device's account.
func (h *Hub) RoomForChannel(ctx context.Context, entry store.PlayableEntry, deviceID int64) error {
	if h.accountFull(ctx, deviceID) {
		return ErrAccountLimit
	}
	if !h.AvailableChannel(ctx, entry, deviceID) {
		return ErrLimit
	}
	return nil
}

// noPlace answers a request of an open session that could not begin, err
// saying why as begin and beginTurn do: a stream that had
// stopped finds its account or its source full, or the session has ended.
// Its player asks again.
func (h *Hub) noPlace(w http.ResponseWriter, s *session, err error) {
	src := h.source(s.sourceID)
	switch {
	case errors.Is(err, errNoTurn):
		// Its player went away, or its session ended, while it waited.
	case errors.Is(err, errEnded):
		http.Error(w, "this stream has ended", http.StatusNotFound)
	case errors.Is(err, ErrAccountLimit):
		h.log.Warn("a stream that had stopped cannot go on: the account plays as many streams as it may",
			s.what(), s.channel, "source", src.Name, "device", s.deviceID)
		http.Error(w, "this account plays as many streams as it may", http.StatusServiceUnavailable)
	default:
		h.log.Warn("a stream that had stopped cannot go on: the source is at its connection limit",
			s.what(), s.channel, "source", src.Name, "limit", src.MaxConnections, "device", s.deviceID)
		http.Error(w, "the source has no free connection", http.StatusServiceUnavailable)
	}
}

// refused answers a request whose stream could not start, err saying why:
// ErrAccountLimit, ErrLimit, or the Resolver's reason.
func (h *Hub) refused(w http.ResponseWriter, err error, what, name string, sourceID, deviceID int64) {
	src := h.source(sourceID)
	switch {
	case errors.Is(err, errStopping):
		http.Error(w, "the server is stopping", http.StatusServiceUnavailable)
	case errors.Is(err, ErrAccountLimit):
		h.log.Warn("stream refused: the account plays as many streams as it may", what, name, "source", src.Name,
			"device", deviceID)
		http.Error(w, "this account plays as many streams as it may", http.StatusServiceUnavailable)
	default:
		h.log.Warn("stream refused: the source is at its connection limit", what, name, "source", src.Name,
			"limit", src.MaxConnections, "device", deviceID)
		http.Error(w, "the source has no free connection", http.StatusServiceUnavailable)
	}
}
