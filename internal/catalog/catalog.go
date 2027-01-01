// SPDX-License-Identifier: AGPL-3.0-or-later

// Package catalog keeps the channel catalog up to date: it reads each enabled
// source when the server starts, when its settings change and then on its
// schedule, and stores what the source lists. An M3U source is a playlist;
// an Xtream source is a server, read through its API (D50). A Jellyfin
// server lists no channels: its read checks that it answers and that the
// API key works, and leaves its films and series to the library (D66). So
// does a folder's: it checks that the folder can be read and holds films or
// series (D67). A Stalker portal is read as the box that its provider
// registered (D76), in the session that the source's streams share.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"overscan.gureet.ca/internal/adapters/folder"
	"overscan.gureet.ca/internal/adapters/jellyfin"
	"overscan.gureet.ca/internal/adapters/m3u"
	"overscan.gureet.ca/internal/adapters/plex"
	"overscan.gureet.ca/internal/adapters/stalker"
	"overscan.gureet.ca/internal/adapters/xtream"
	"overscan.gureet.ca/internal/catchup"
	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/netguard"
	"overscan.gureet.ca/internal/redirects"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/textclean"
)

// Limits on what a refresh reads.
const (
	maxPlaylistBytes = 256 << 20
	fetchTimeout     = 5 * time.Minute
	// MaxChannels is the most channels that Overscan keeps of one source:
	// the first that it lists, of the categories that it brings (D205).
	MaxChannels = 200_000
	// maxListed is the most channels that a read goes through. A source
	// that lists more is taken for one that never ends, and is not read.
	maxListed      = 1_000_000
	maxTextLen     = 200  // bytes of a name, group or guide ID
	maxURLLen      = 4096 // bytes of a stream or logo address
	maxArchiveDays = 60
)

// Refresher reads sources and stores their catalogs. It reads the sources
// themselves from the store (D46).
type Refresher struct {
	store     *store.Store
	log       *slog.Logger
	client    *http.Client
	userAgent string
	now       func() time.Time
	guide     *guide.Reader // reads each source's guide after its channels (D51)
	stalker   *stalker.Pool // the sessions of Stalker portals (D76)
	// own hears when a source's channels or guide change, so that the
	// channels are matched with the guides of the household's own again
	// (D139).
	own interface{ SourcesChanged() }

	reload  chan struct{}
	changed func([]store.Source)

	mu    sync.Mutex
	locks map[int64]*sync.Mutex // by source: one refresh of a source at a time
	// guides holds, by source, the lock that a read of its guide takes:
	// one at a time; reading, the sources whose guides are being read.
	guides  map[int64]*sync.Mutex
	reading map[int64]bool
	// woken holds, by source, what makes its loop work out again when its
	// guide is due, after a read of it that the loop did not make.
	woken map[int64]chan struct{}
	// base is Run's context, under which a guide read that RefreshNow
	// starts goes on; background counts those reads, which Run waits for.
	base       context.Context
	background sync.WaitGroup
	// mayBeEmpty is a folder that may hold no films or series: the
	// recordings folder (D89).
	mayBeEmpty string

	// Overridden by tests.
	maxBytes    int64
	maxChannels int
	firstRetry  time.Duration
}

// NewRefresher returns a refresher that stores catalogs in st. It fetches
// playlists as Overscan/version unless a source names another user agent.
func NewRefresher(st *store.Store, log *slog.Logger, version string) *Refresher {
	return &Refresher{
		store:       st,
		log:         log,
		client:      redirects.Client(&http.Client{Timeout: fetchTimeout}),
		userAgent:   "Overscan/" + version,
		now:         time.Now,
		guide:       guide.New(st, log, version),
		stalker:     stalker.NewPool(nil),
		reload:      make(chan struct{}, 1),
		locks:       map[int64]*sync.Mutex{},
		guides:      map[int64]*sync.Mutex{},
		reading:     map[int64]bool{},
		woken:       map[int64]chan struct{}{},
		maxBytes:    maxPlaylistBytes,
		maxChannels: MaxChannels,
		firstRetry:  time.Minute,
	}
}

// OnChange makes the refresher call fn with every source each time it reads
// them: when Run starts, and after each Reload. Call it before Run.
func (r *Refresher) OnChange(fn func([]store.Source)) { r.changed = fn }

// UseStalker makes the refresher, and the guide reader, read Stalker
// portals in the sessions of pool, which the stream hub shares (D76).
// Call it before Run.
func (r *Refresher) UseStalker(pool *stalker.Pool) {
	r.stalker = pool
	r.guide.UseStalker(pool)
}

// UseOwnGuides makes the refresher tell own whenever a source's channels or
// guide change (D139). Call it before Run.
func (r *Refresher) UseOwnGuides(own interface{ SourcesChanged() }) { r.own = own }

func (r *Refresher) sourcesChanged() {
	if r.own != nil {
		r.own.SourcesChanged()
	}
}

// Reload makes Run read the sources again, after they changed.
func (r *Refresher) Reload() {
	select {
	case r.reload <- struct{}{}:
	default: // one is pending already
	}
}

// Run refreshes each enabled source now and then every src.Refresh, until
// ctx is done. After a failed refresh it tries again sooner: after a minute,
// then twice as long each time, up to the source's interval. When a source's
// settings change, it starts over with the new ones. It reads the source's
// guide after its channels, and between two refreshes, whenever that is due.
func (r *Refresher) Run(ctx context.Context) {
	r.mu.Lock()
	r.base = ctx
	r.mu.Unlock()
	loops := map[int64]*loop{}
	defer func() {
		for _, l := range loops {
			l.stop()
		}
		r.background.Wait()
	}()
	for ctx.Err() == nil {
		r.sync(ctx, loops)
		select {
		case <-ctx.Done():
		case <-r.reload:
		}
	}
}

// loop refreshes one source on its schedule.
type loop struct {
	settings source.Settings
	cancel   context.CancelFunc
	done     chan struct{}
}

func (l *loop) stop() {
	l.cancel()
	<-l.done
}

// sync starts a loop for each enabled source that has none, and starts again
// those whose settings changed or that are gone or off.
func (r *Refresher) sync(ctx context.Context, loops map[int64]*loop) {
	sources, err := r.store.Sources(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("cannot read the sources", "error", err)
		}
		return
	}
	if r.changed != nil {
		r.changed(sources)
	}
	want := map[int64]source.Settings{}
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		settings, err := r.store.SourceSettings(ctx, src.ID)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			r.unreadable(ctx, src, err)
			continue
		}
		want[src.ID] = settings
	}
	for id, l := range loops {
		if settings, ok := want[id]; !ok || settings != l.settings {
			l.stop()
			delete(loops, id)
		}
	}
	for id, settings := range want {
		if _, ok := loops[id]; !ok {
			loopCtx, cancel := context.WithCancel(ctx)
			l := &loop{settings: settings, cancel: cancel, done: make(chan struct{})}
			go func() {
				defer close(l.done)
				r.loop(loopCtx, settings, id)
			}()
			loops[id] = l
		}
	}
}

// unreadable records why an enabled source cannot be read.
func (r *Refresher) unreadable(ctx context.Context, src store.Source, err error) {
	why := "its address cannot be read"
	switch {
	case errors.Is(err, store.ErrNoAddress):
		why = "it has no address; enter one in the admin"
	case errors.Is(err, store.ErrUnreadable):
		why = "its address was saved with another key file; enter it again in the admin, or put back the key file that saved it"
	}
	r.log.Warn("source cannot be read: "+why, "source", src.Name)
	if err := r.store.SetRefreshResult(ctx, src.ID, r.now(), why); err != nil {
		r.log.Error("cannot record a refresh", "source", src.Name, "error", err)
	}
}

func (r *Refresher) loop(ctx context.Context, src source.Settings, id int64) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	woken := r.wokenBy(id)
	refresh := time.Now()      // when the channels are due
	var failingSince time.Time // zero while their refreshes work
	retry := r.firstRetry
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-woken:
		}
		worked := false
		if !time.Now().Before(refresh) {
			_, err := r.Refresh(ctx, src, id)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				if failingSince.IsZero() {
					failingSince = time.Now()
				}
				refresh = time.Now().Add(retry)
				retry = min(2*retry, src.Refresh)
			default:
				worked, failingSince, retry = true, time.Time{}, r.firstRetry
				refresh = time.Now().Add(src.Refresh)
			}
		}
		wait := time.Until(refresh)
		// A source that cannot be reached for a moment, as when the server
		// starts before its network, has its guide read after its channels
		// as usual. One that fails for longer gets its guide all the same,
		// which may come from elsewhere.
		if failingSince.IsZero() || time.Since(failingSince) >= r.guide.Retry {
			until, ok, err := r.guide.Wait(ctx, src, id)
			if err != nil || ok && until == 0 {
				worked = r.readGuide(ctx, src, id) || worked
				until, ok, err = r.guide.Wait(ctx, src, id)
			}
			switch {
			case err != nil: // the database cannot say when the guide is due
				wait = min(wait, r.guide.Retry)
			case ok:
				if until == 0 { // the read failed, and could not be recorded
					until = r.guide.Retry
				}
				wait = min(wait, until)
			}
		}
		// A refresh and a guide read build large lists that are garbage
		// once stored. Give that memory back to the system now, rather than
		// over the next minutes, so that the server stays small while it
		// idles (the plan's section 15).
		if worked {
			debug.FreeOSMemory()
		}
		timer.Reset(wait)
	}
}

// wokenBy returns the channel on which a source's loop hears of a read of
// its guide that it did not make.
func (r *Refresher) wokenBy(id int64) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.woken[id] == nil {
		r.woken[id] = make(chan struct{}, 1)
	}
	return r.woken[id]
}

// wake makes a source's loop work out again when its guide is due.
func (r *Refresher) wake(id int64) {
	select {
	case r.wokenBy(id) <- struct{}{}:
	default:
	}
}

// RefreshNow reads a source now, whatever its schedule, and stores its
// catalog. If that works and the source's guide is due, as it is after a
// change to the categories that the source brings (D135), it then reads
// the guide too, after it returns.
func (r *Refresher) RefreshNow(ctx context.Context, id int64) (store.CatalogChanges, error) {
	settings, err := r.store.SourceSettings(ctx, id)
	if err != nil {
		return store.CatalogChanges{}, err
	}
	ch, err := r.Refresh(ctx, settings, id)
	if err != nil {
		return ch, err
	}
	r.mu.Lock()
	base := r.base
	if base != nil && base.Err() == nil {
		r.background.Add(1)
	} else {
		base = nil
	}
	r.mu.Unlock()
	if base != nil {
		go func() {
			defer r.background.Done()
			r.readGuide(base, settings, id)
			r.wake(id)
		}()
	}
	return ch, nil
}

// readGuide reads a source's guide if it is due, one read of a source's
// guide at a time, and reports whether it did. Its failures are logged and
// recorded; the next is tried after guide.RetryAfter.
func (r *Refresher) readGuide(ctx context.Context, src source.Settings, id int64) bool {
	unlock := r.lockGuide(id)
	defer unlock()
	read, _, err := r.guide.ReadIfDue(ctx, src, id)
	if read && err == nil {
		r.sourcesChanged()
	}
	return read
}

// lockGuide takes the lock of a source's guide, and marks the guide as
// being read until the function it returns unlocks it.
func (r *Refresher) lockGuide(id int64) (unlock func()) {
	r.mu.Lock()
	l, ok := r.guides[id]
	if !ok {
		l = &sync.Mutex{}
		r.guides[id] = l
	}
	r.mu.Unlock()
	l.Lock()
	r.mu.Lock()
	r.reading[id] = true
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.reading, id)
		r.mu.Unlock()
		l.Unlock()
	}
}

// GuideReading reports whether a source's guide is being read, or checked
// for whether it is due.
func (r *Refresher) GuideReading(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reading[id]
}

// ErrNoGuideReads is ReadGuideNow's error when the refresher does not run,
// or no longer does.
var ErrNoGuideReads = errors.New("catalog: guides are not read now")

// ReadGuideNow reads a source's guide now, due or not, once a read of it
// under way ends. The read goes on under Run's context if ctx ends first:
// ReadGuideNow returns ctx's error then, and the source's guide state says
// how the read went once it ends.
func (r *Refresher) ReadGuideNow(ctx context.Context, id int64) (guide.Result, error) {
	settings, err := r.store.SourceSettings(ctx, id)
	if err != nil {
		return guide.Result{}, err
	}
	r.mu.Lock()
	base := r.base
	if r.guide == nil || base == nil || base.Err() != nil {
		r.mu.Unlock()
		return guide.Result{}, ErrNoGuideReads
	}
	r.background.Add(1)
	r.mu.Unlock()
	type outcome struct {
		res guide.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		defer r.background.Done()
		var o outcome
		func() {
			unlock := r.lockGuide(id)
			defer unlock()
			o.res, o.err = r.guide.Read(base, settings, id)
		}()
		r.wake(id)
		// The guide is no longer marked as being read by the time the
		// caller hears how the read went.
		if o.err == nil {
			r.sourcesChanged()
		}
		done <- o
	}()
	select {
	case o := <-done:
		return o.res, o.err
	case <-ctx.Done():
		return guide.Result{}, ctx.Err()
	}
}

// Tested is what a test of a source found.
type Tested struct {
	Channels int // the channels it lists, those past MaxChannels included
	Skipped  int // entries left out: movies, series and IDs or addresses that cannot play
	// Account is what an Xtream server or a Stalker portal says about the
	// account, nil for other sources and when the server did not say.
	Account *xtream.Account
	// Server is what a media server, Jellyfin or Plex, says about itself,
	// and Libraries are the names of its libraries that hold films or
	// series; nil for other sources.
	Server    *Server
	Libraries []string
	// Folder is a folder's name, and Films and Series what it holds; "" and
	// 0 for other sources.
	Folder        string
	Films, Series int
}

// Server is what a media server says about itself.
type Server struct {
	Name    string // as its owner named it
	Version string // such as 10.11.2
}

// Test reads a source without storing anything, to see whether its settings
// work.
func (r *Refresher) Test(ctx context.Context, src source.Settings) (Tested, error) {
	res, err := r.read(ctx, src, 0)
	if err == nil && res.listed.Total() == 0 && src.HasChannels() {
		err = noChannels(src, res.skipped)
	}
	return Tested{Channels: res.listed.Total(), Skipped: res.skipped, Account: res.account, Server: res.server,
		Libraries: res.libraries, Folder: res.folder, Films: res.films, Series: res.series}, err
}

// noChannels is the error for a source that lists no channels.
func noChannels(src source.Settings, skipped int) error {
	switch src.Type {
	case source.TypeXtream:
		return errors.New("the server lists no live channels")
	case source.TypeStalker:
		return errors.New("the portal lists no live channels")
	}
	if skipped > 0 {
		return errors.New("the playlist lists no channel that can play, only entries such as movies, series and addresses that are not http or https")
	}
	return errors.New("the playlist lists no channels")
}

// lock returns the lock that a source's refreshes take.
func (r *Refresher) lock(id int64) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.locks[id]
	if !ok {
		l = &sync.Mutex{}
		r.locks[id] = l
	}
	return l
}

// Refresh reads a source and stores its catalog. If the source cannot be
// read, or lists no channels, the catalog stays as it was. Neither the log
// nor the stored error ever shows the source's address, which can hold
// credentials.
func (r *Refresher) Refresh(ctx context.Context, src source.Settings, id int64) (store.CatalogChanges, error) {
	l := r.lock(id)
	l.Lock()
	defer l.Unlock()
	start := r.now()
	res, err := r.read(ctx, src, id)
	if res.account != nil {
		r.recordAccount(ctx, src, id, *res.account)
	}
	if err == nil && src.Type == source.TypeXtream {
		err = r.adoptPlaylistKeys(ctx, src, id, res.channels)
	}
	if err == nil && res.listed.Total() == 0 && src.HasChannels() {
		err = noChannels(src, res.skipped)
	}
	var changes store.CatalogChanges
	if err == nil {
		// For a source without channels, this retires those that it listed
		// as another type.
		changes, err = r.store.ApplyRead(ctx, id, res.channels, &res.listed, r.now())
	}
	if err == nil && src.Type != source.TypeXtream && src.Type != source.TypeStalker {
		err = r.store.SetListedGuide(ctx, id, res.listedGuide)
	}
	if err != nil {
		if ctx.Err() != nil {
			return changes, err
		}
		r.log.Warn("source refresh failed; its channels stay as they were", "source", src.Name, "error", err)
		if serr := r.store.SetRefreshResult(ctx, id, r.now(), err.Error()); serr != nil {
			r.log.Error("cannot record a refresh", "source", src.Name, "error", serr)
		}
		return changes, err
	}
	if err := r.store.SetRefreshResult(ctx, id, r.now(), ""); err != nil {
		r.log.Error("cannot record a refresh", "source", src.Name, "error", err)
	}
	r.sourcesChanged()
	switch {
	case res.server != nil:
		r.log.Info("source checked", "source", src.Name, "server_version", res.server.Version,
			"libraries", len(res.libraries), "took", r.now().Sub(start).Round(time.Millisecond))
		return changes, nil
	case src.Type == source.TypeFolder:
		r.log.Info("source checked", "source", src.Name, "films", res.films, "series", res.series,
			"skipped", res.skipped, "took", r.now().Sub(start).Round(time.Millisecond))
		return changes, nil
	}
	r.log.Info("source refreshed", "source", src.Name, "channels", changes.Added+changes.Updated,
		"added", changes.Added, "missing", changes.Missing, "removed", changes.Purged,
		"left_out", changes.LeftOut, "skipped", res.skipped, "took", r.now().Sub(start).Round(time.Millisecond))
	if changes.Over > 0 {
		r.log.Warn("a source lists more channels than Overscan keeps of one; the rest are left out until categories are",
			"source", src.Name, "kept", len(res.channels), "over", changes.Over)
	}
	return changes, nil
}

// recordAccount stores what an Xtream server or a Stalker portal said about
// a source's account.
// When the account's limit of streams changes, OnChange's function hears of
// the sources again, so that the stream hub keeps to the new limit.
func (r *Refresher) recordAccount(ctx context.Context, src source.Settings, id int64, a xtream.Account) {
	changed, err := r.store.SetSourceAccount(ctx, id, store.SourceAccount{
		Status: a.Status, ExpiresAt: a.ExpiresAt, MaxConnections: a.MaxConnections, TimeZone: a.TimeZone})
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("cannot record a source's account", "source", src.Name, "error", err)
		}
		return
	}
	if !changed || r.changed == nil {
		return
	}
	sources, err := r.store.Sources(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("cannot read the sources", "error", err)
		}
		return
	}
	r.changed(sources)
}

// adoptPlaylistKeys finds, for an Xtream source that was a playlist of the
// same server, the channels that the playlist stored, by the stream IDs in
// their addresses, and makes their keys the AltKeys of the channels it lists
// now. Stream IDs are exact where the names that readXtream matches by can
// differ, so when any channel is found this way, only these AltKeys count.
func (r *Refresher) adoptPlaylistKeys(ctx context.Context, src source.Settings, id int64, channels []store.CatalogChannel) error {
	old, err := r.store.StreamsByKey(ctx, id, xtreamKeyPrefix)
	if err != nil || len(old) == 0 {
		return err
	}
	byStream := map[string]string{}
	for key, address := range old {
		if sid, ok := xtreamStreamID(address, src.Username, src.Password); ok {
			byStream[sid] = key
		}
	}
	if len(byStream) == 0 {
		return nil
	}
	for i := range channels {
		channels[i].AltKey = byStream[strings.TrimPrefix(channels[i].IdentityKey, xtreamKeyPrefix)]
	}
	return nil
}

// xtreamKeyPrefix starts the identity key of an Xtream source's channel,
// before its stream ID.
const xtreamKeyPrefix = "xtream:"

// xtreamStreamID returns the stream ID in the address of a live stream on
// an Xtream server: .../live/USER/PASS/ID.ts or .m3u8, or /USER/PASS/ID
// (docs/protocol/xtream-api-notes.md, section 4). Given a login, USER and
// PASS must be it.
func xtreamStreamID(address, username, password string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil {
		return "", false
	}
	segs := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	n := len(segs)
	if n < 3 || !(n == 3 || segs[n-4] == "live") {
		return "", false
	}
	sid, ext, _ := strings.Cut(segs[n-1], ".")
	if sid == "" || len(sid) > 18 || strings.Trim(sid, "0123456789") != "" || (ext != "" && ext != "ts" && ext != "m3u8") {
		return "", false
	}
	user, err1 := url.PathUnescape(segs[n-3])
	pass, err2 := url.PathUnescape(segs[n-2])
	if err1 != nil || err2 != nil || username != "" && (user != username || pass != password) {
		return "", false
	}
	return sid, true
}

// readResult is what reading a source found.
type readResult struct {
	channels []store.CatalogChannel // those kept
	listed   store.Tally            // every channel that it lists, by category
	skipped  int                    // entries left out: movies, series, and unusable addresses or IDs
	account  *xtream.Account        // what an Xtream server or a Stalker portal says about the account
	// listedGuide is the guide's address that a playlist names, "" if none.
	listedGuide string
	// server is what a media server says about itself, and libraries the
	// names of its libraries of films or series.
	server    *Server
	libraries []string
	// folder is a folder's name, and films and series what it holds.
	folder        string
	films, series int
}

// read fetches and parses a source: the one stored under id, or for a test
// of settings, 0.
func (r *Refresher) read(ctx context.Context, src source.Settings, id int64) (readResult, error) {
	switch src.Type {
	case source.TypeXtream:
		return r.readXtream(ctx, src, id)
	case source.TypeStalker:
		ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
		defer cancel()
		return r.readStalker(ctx, src, id)
	case source.TypeJellyfin:
		return r.readJellyfin(ctx, src)
	case source.TypePlex:
		return r.readPlex(ctx, src)
	case source.TypeFolder:
		return r.readFolder(ctx, src)
	}
	return r.readPlaylist(ctx, src, id)
}

// readPlaylist reads an M3U source.
func (r *Refresher) readPlaylist(ctx context.Context, src source.Settings, id int64) (readResult, error) {
	list, err := r.newListing(ctx, id)
	if err != nil {
		return readResult{}, err
	}
	body, err := r.open(ctx, src)
	if err != nil {
		return readResult{}, err
	}
	defer body.Close()

	skipped := 0
	header, err := m3u.Parse(body, func(e m3u.Entry) error {
		if !usableStream(e.URL) || isMovieOrSeries(e.URL) {
			skipped++
			return nil
		}
		name := e.Title
		if strings.TrimSpace(name) == "" {
			name = e.Attrs["tvg-name"]
		}
		return list.add(clean(e.Group), keyFields{id: e.Attrs["tvg-id"], name: name, group: e.Group},
			func(i int) store.CatalogChannel { return channel(e, i) })
	})
	if err != nil {
		return readResult{}, err
	}
	if n := header.TooLong; n > 0 {
		if list.tally.Total() == 0 {
			return readResult{}, fmt.Errorf("the playlist's entries have lines longer than %d KiB", m3u.MaxLineLen>>10)
		}
		r.log.Warn("entries of a playlist are left out: their lines are too long", "source", src.Name, "entries", n, "longest_kib", m3u.MaxLineLen>>10)
		skipped += n
	}
	list.keys(func(c *store.CatalogChannel, key string, f keyFields) {
		c.IdentityKey = key
		if id := strings.TrimSpace(f.id); id != "" {
			if shared := guideKeyPrefix + id; shared == key {
				c.NameKey = store.NameKey(f.name, f.group)
			} else {
				c.SharedKey = shared
			}
		}
		// A playlist from an Xtream server that this source was before
		// finds its channels under their stream IDs.
		if sid, ok := xtreamStreamID(c.StreamURL, "", ""); ok {
			c.AltKey = xtreamKeyPrefix + sid
		}
	})
	return readResult{channels: list.kept, listed: list.tally, skipped: skipped, listedGuide: guide.ListedGuide(header.Attrs)}, nil
}

// listing gathers the channels that a source lists, as they come: it keeps
// those of the categories that the source brings, up to a number of them,
// and counts the others, so that a source with more than Overscan keeps
// brings what fits rather than nothing (D205).
type listing struct {
	brings func(category string) bool
	most   int // how many channels it keeps
	kept   []store.CatalogChannel
	tally  store.Tally
	// fields are what the keys of the channels are made from, of those kept
	// and of those in categories left out: a channel's key depends on the
	// others with its name or its guide ID, and must not change when a
	// category is ticked. at holds, by channel kept, its place in them.
	fields []keyFields
	at     []int
	groups map[string]string // the names of groups in fields, each held once
}

// newListing starts the listing of the source stored under id, or for a test
// of settings, 0, which brings every category.
func (r *Refresher) newListing(ctx context.Context, id int64) (*listing, error) {
	l := &listing{brings: func(string) bool { return true }, most: r.maxChannels, groups: map[string]string{}}
	if id != 0 {
		var err error
		if l.brings, err = r.store.Brings(ctx, id, store.KindLive); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// add counts a channel of a category, and keeps what build makes of it if
// there is a place for it. build gets the channel's place in the source's
// list, from 0.
func (l *listing) add(category string, f keyFields, build func(i int) store.CatalogChannel) error {
	i := l.tally.Total()
	if i == maxListed {
		return fmt.Errorf("the source lists more than %d channels", maxListed)
	}
	l.tally.Count(category)
	brought := l.brings(category)
	if brought && len(l.kept) == l.most {
		return nil
	}
	// Strings of their own, so that they do not hold the line or the
	// answer that they are from.
	group, ok := l.groups[f.group]
	if !ok {
		group = strings.Clone(f.group)
		l.groups[group] = group
	}
	l.fields = append(l.fields, keyFields{id: strings.Clone(f.id), name: strings.Clone(f.name), group: group})
	if brought {
		l.at = append(l.at, len(l.fields)-1)
		l.kept = append(l.kept, build(i))
	}
	return nil
}

// keys calls set with each channel kept, the key that a playlist gives it,
// and what that is made from. It is called once, when the list has ended.
func (l *listing) keys(set func(c *store.CatalogChannel, key string, f keyFields)) {
	keys := identityKeys(l.fields)
	for i, at := range l.at {
		set(&l.kept[i], keys[at], l.fields[at])
	}
	l.fields, l.at, l.groups = nil, nil, nil
}

// readXtream reads an Xtream source through the API: the account, then the
// live categories and channels (D50). A channel's identity is the server's
// stream ID; its AltKey is the key that the server's own M3U playlist would
// give it, so that a playlist source that becomes an Xtream source keeps its
// channels. Its stream reference names the format that the account allows,
// ts where it can.
func (r *Refresher) readXtream(ctx context.Context, src source.Settings, id int64) (readResult, error) {
	c := xtream.New(src, r.client, r.userAgent)
	c.MaxBytes = r.maxBytes
	var res readResult
	list, err := r.newListing(ctx, id)
	if err != nil {
		return res, err
	}
	account, err := c.Account(ctx)
	var aerr *xtream.AccountError
	if err == nil || errors.As(err, &aerr) {
		res.account = &account
	}
	if err != nil {
		return res, err
	}
	categories, err := c.LiveCategories(ctx)
	if err != nil {
		return res, fmt.Errorf("live categories: %w", err)
	}
	names := make(map[string]string, len(categories))
	for _, cat := range categories {
		names[cat.ID] = cat.Name
	}
	format := account.Format()
	seen := map[int64]bool{}
	repeats := 0
	skipped, err := c.LiveStreams(ctx, func(st xtream.Stream) error {
		if seen[st.ID] {
			repeats++
			return nil
		}
		seen[st.ID] = true
		group := names[st.CategoryID]
		return list.add(clean(group), keyFields{id: st.EPGChannelID, name: st.Name, group: group}, func(i int) store.CatalogChannel {
			id := strconv.FormatInt(st.ID, 10)
			ch := store.CatalogChannel{
				IdentityKey: xtreamKeyPrefix + id,
				Name:        clean(st.Name),
				Category:    clean(group),
				XMLTVID:     clean(st.EPGChannelID),
				StreamURL:   "live/" + id + "." + format,
				ArchiveDays: min(st.ArchiveDays, maxArchiveDays),
				Logo:        logo(st.Icon),
				Adult:       st.Adult,
				// The Xtream notes take streams of this type for radio
				// stations (section 3, D87).
				Radio: st.Type == "radio_streams",
			}
			if ch.Name == "" {
				ch.Name = "Channel " + strconv.Itoa(i+1)
			}
			if st.Num > 0 && st.Num < 100_000 {
				ch.Number = int(st.Num)
			}
			return ch
		})
	})
	if err != nil {
		return res, fmt.Errorf("live channels: %w", err)
	}
	list.keys(func(c *store.CatalogChannel, key string, _ keyFields) { c.AltKey = key })
	res.channels, res.listed, res.skipped = list.kept, list.tally, skipped+repeats
	return res, nil
}

// readStalker reads a Stalker portal as the box that its provider
// registered (D76): the account, then the genres and the live channels. A
// channel's identity is the portal's ID for it, its AltKey the key that a
// playlist of the same channels would give it, and its stream reference
// its cmd, which the stream hub turns into a link when it plays. A refresh
// reads in the session that the source's streams share; a test (id 0)
// signs in with a client of its own.
func (r *Refresher) readStalker(ctx context.Context, src source.Settings, id int64) (readResult, error) {
	list, err := r.newListing(ctx, id)
	if err != nil {
		return readResult{}, err
	}
	config := stalker.FromSettings(src)
	var c *stalker.Client
	if id == 0 {
		c, err = r.stalker.NewClient(config)
		if err == nil {
			_, err = c.SignIn(ctx)
		}
	} else {
		c, err = r.stalker.Client(id, config)
	}
	if err != nil {
		return readResult{}, err
	}
	var res readResult
	ends, err := c.Account(ctx)
	if errors.Is(err, stalker.ErrNoAction) {
		err = nil // a portal without account_info
	}
	if err != nil {
		return res, err
	}
	if ends.IsZero() {
		ends = c.Profile().Expires
	}
	res.account = &xtream.Account{Status: "Active", ExpiresAt: ends}
	if !ends.IsZero() && ends.Before(r.now()) {
		res.account.Status = "Expired"
	}
	genres, err := c.Genres(ctx)
	if err != nil {
		return res, err
	}
	names := make(map[string]string, len(genres))
	censored := map[string]bool{}
	for _, g := range genres {
		names[g.ID] = g.Title
		censored[g.ID] = g.Censored
	}
	skipped, err := c.Channels(ctx, func(ch stalker.Channel) error {
		group := names[ch.GenreID]
		return list.add(clean(group), keyFields{id: ch.XMLTVID, name: ch.Name, group: group}, func(i int) store.CatalogChannel {
			out := store.CatalogChannel{
				IdentityKey: source.StalkerKeyPrefix + ch.ID,
				Name:        clean(ch.Name),
				Category:    clean(group),
				XMLTVID:     clean(ch.XMLTVID),
				StreamURL:   ch.Cmd,
				ArchiveDays: min((ch.ArchiveHours+23)/24, maxArchiveDays),
				Logo:        logo(ch.Logo),
				Adult:       ch.Censored || censored[ch.GenreID],
			}
			if out.Name == "" {
				out.Name = "Channel " + strconv.Itoa(i+1)
			}
			if ch.Number > 0 && ch.Number < 100_000 {
				out.Number = ch.Number
			}
			return out
		})
	})
	if err != nil {
		return res, err
	}
	list.keys(func(c *store.CatalogChannel, key string, _ keyFields) { c.AltKey = key })
	res.channels, res.listed, res.skipped = list.kept, list.tally, skipped
	return res, nil
}

// readJellyfin checks a Jellyfin server (D66): that it answers, that it
// takes the API key and, for a source that names a user, that the user is
// there; and finds the libraries of films and series that boxes will see.
// A server without any is an error, since boxes would find nothing.
func (r *Refresher) readJellyfin(ctx context.Context, src source.Settings) (readResult, error) {
	c := jellyfin.New(src, r.client, r.userAgent)
	c.MaxBytes = r.maxBytes
	info, err := c.Info(ctx)
	if err != nil {
		return readResult{}, err
	}
	libraries, err := c.Libraries(ctx)
	if err != nil {
		return readResult{}, err
	}
	if len(libraries) == 0 {
		if src.Username != "" {
			return readResult{}, fmt.Errorf("the user %q sees no libraries of films or shows", src.Username)
		}
		return readResult{}, errors.New("the server has no libraries of films or shows")
	}
	res := readResult{server: &Server{Name: info.Name, Version: info.Version}}
	for _, l := range libraries {
		res.libraries = append(res.libraries, l.Name)
	}
	return res, nil
}

// readPlex checks a Plex server (D72): that it answers and takes the token;
// and finds the libraries of films and shows that boxes will see, which are
// the ones the token's account sees. A server without any is an error,
// since boxes would find nothing.
func (r *Refresher) readPlex(ctx context.Context, src source.Settings) (readResult, error) {
	c := plex.New(src, r.client, r.userAgent)
	c.MaxBytes = r.maxBytes
	info, err := c.Info(ctx)
	if err != nil {
		return readResult{}, err
	}
	libraries, err := c.Libraries(ctx)
	if err != nil {
		return readResult{}, err
	}
	if len(libraries) == 0 {
		return readResult{}, errors.New("the token's account sees no libraries of films or shows")
	}
	res := readResult{server: &Server{Name: info.Name, Version: info.Version}}
	for _, l := range libraries {
		res.libraries = append(res.libraries, l.Name)
	}
	return res, nil
}

// AllowEmpty lets the folder at dir hold no films or series without its
// source's checks failing: the recordings folder, which is empty until the
// first recording is made (D89).
func (r *Refresher) AllowEmpty(dir string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mayBeEmpty = filepath.Clean(dir)
}

// readFolder checks a folder (D67): that it can be read, and that it holds
// films or series, which it counts, unless it may be empty. Videos that
// cannot be read are counted as skipped.
func (r *Refresher) readFolder(ctx context.Context, src source.Settings) (readResult, error) {
	f, err := folder.Open(src.URL)
	if err != nil {
		return readResult{}, err
	}
	defer f.Close()
	films, series, skipped, err := f.Count(ctx)
	if err != nil {
		return readResult{}, err
	}
	r.mu.Lock()
	mayBeEmpty := r.mayBeEmpty != "" && filepath.Clean(src.URL) == r.mayBeEmpty
	r.mu.Unlock()
	if films+series == 0 && !mayBeEmpty {
		return readResult{}, errors.New("the folder holds no films or series")
	}
	return readResult{folder: f.Name(), films: films, series: series, skipped: skipped}, nil
}

// open returns the playlist's content.
func (r *Refresher) open(ctx context.Context, src source.Settings) (io.ReadCloser, error) {
	if src.IsFile() {
		f, err := openPlaylistFile(src.URL)
		if err != nil {
			return nil, err
		}
		return &capReader{r: f, c: f, left: r.maxBytes}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, errors.New("the address is not valid")
	}
	ua := src.UserAgent
	if ua == "" {
		ua = r.userAgent
	}
	req.Header.Set("User-Agent", ua)
	resp, err := netguard.Client(r.client, src.PublicOnly).Do(req)
	if err != nil {
		// A url.Error quotes the address; keep only what went wrong.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("fetch: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("the server answered %s", resp.Status)
	}
	return &capReader{r: resp.Body, c: resp.Body, left: r.maxBytes}, nil
}

// Why a playlist file cannot be read, without its path, which is sealed
// as a source's address is (D46).
var (
	errPlaylistMissing    = errors.New("the playlist file does not exist")
	errPlaylistDenied     = errors.New("Overscan may not read the playlist file")
	errPlaylistNotRegular = errors.New("the playlist is not a regular file")
)

// openPlaylistFile opens a playlist file, which must be a regular file: a
// named pipe or a device could hold a refresh up for ever, or give data
// without end, and a directory is no playlist.
func openPlaylistFile(path string) (*os.File, error) {
	opened := func(err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return errPlaylistMissing
		case errors.Is(err, fs.ErrPermission):
			return errPlaylistDenied
		}
		return errors.New("the playlist file cannot be read")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, opened(err)
	}
	if !info.Mode().IsRegular() {
		return nil, errPlaylistNotRegular
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, opened(err)
	}
	// What the path names may have changed since it was looked at.
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errPlaylistNotRegular
	}
	return f, nil
}

// capReader fails once more than left bytes have been read.
type capReader struct {
	r    io.Reader
	c    io.Closer
	left int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return n, errTooLarge
	}
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
	}
	return n, err
}

func (c *capReader) Close() error { return c.c.Close() }

var errTooLarge = fmt.Errorf("the playlist is larger than %d MiB", maxPlaylistBytes>>20)

// usableStream reports whether s is a stream's address that the server can
// play: http or https, and not too long. Others, such as udp, rtsp or rtmp,
// it cannot.
func usableStream(s string) bool {
	if len(s) > maxURLLen {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// isMovieOrSeries reports whether a stream address is a movie or an episode
// in the layout that Xtream-style providers use in their M3U playlists
// (/movie/... and /series/...). Those belong to libraries, not to live TV.
func isMovieOrSeries(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.Contains(p, "/movie/") || strings.Contains(p, "/series/")
}

// channel turns an entry into a catalog channel without its keys, with the
// playlist's header attributes as defaults for its catch-up (D82). i is its
// place in the playlist, for a fallback name.
func channel(e m3u.Entry, i int) store.CatalogChannel {
	name := clean(e.Title)
	if name == "" {
		name = clean(e.Attrs["tvg-name"])
	}
	if name == "" {
		name = "Channel " + strconv.Itoa(i+1)
	}
	c := store.CatalogChannel{
		Name:      name,
		Category:  clean(e.Group),
		XMLTVID:   clean(e.Attrs["tvg-id"]),
		StreamURL: e.URL,
		// radio="true" marks a radio station (playlist notes, D87).
		Radio: strings.EqualFold(strings.TrimSpace(e.Attrs["radio"]), "true"),
		Adult: playlistAdult(e.Attrs),
	}
	if n, err := strconv.Atoi(e.Attrs["tvg-chno"]); err == nil && n > 0 && n < 100_000 {
		c.Number = n
	}
	c.Logo = logo(e.Attrs["tvg-logo"])
	if days, archive, ok := catchup.FromPlaylist(e.Attrs, e.Header, e.URL); ok {
		c.ArchiveDays, c.Catchup = min(days, maxArchiveDays), archive
	} else if days, err := strconv.Atoi(e.Attrs["catchup-days"]); err == nil && days > 0 {
		// An archive that Overscan cannot play: its guide is kept as long.
		c.ArchiveDays = min(days, maxArchiveDays)
	}
	return c
}

// playlistAdult reports whether a playlist's attributes mark a channel for
// adults: adult="1" or "true", in any case, or any parent-code (playlist
// notes, D86).
func playlistAdult(attrs map[string]string) bool {
	switch strings.ToLower(strings.TrimSpace(attrs["adult"])) {
	case "1", "true":
		return true
	}
	return strings.TrimSpace(attrs["parent-code"]) != ""
}

// logo returns s if it is an http or https address that is not too long,
// and "" otherwise.
func logo(s string) string {
	if len(s) > maxURLLen {
		return ""
	}
	if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return s
	}
	return ""
}

// keyFields are what a playlist's identity key is made from: tvg-id, the
// name and the group.
type keyFields struct{ id, name, group string }

// guideKeyPrefix starts the identity key of a playlist's channel that is
// known by its tvg-id, before the tvg-id.
const guideKeyPrefix = "id:"

// identityKeys gives each entry of a playlist a key that stays the same
// across refreshes (plan, section 4): its tvg-id when no other entry shares
// it, or else its normalized name and group, with a running number for
// repeats. A key changes when another entry comes to share the tvg-id or no
// longer does, which CatalogChannel's NameKey and SharedKey tell the store.
func identityKeys(entries []keyFields) []string {
	ids := map[string]int{}
	for _, e := range entries {
		if id := strings.TrimSpace(e.id); id != "" {
			ids[id]++
		}
	}
	keys := make([]string, len(entries))
	seen := map[string]int{}
	for i, e := range entries {
		if id := strings.TrimSpace(e.id); id != "" && ids[id] == 1 {
			keys[i] = guideKeyPrefix + id
			continue
		}
		key := store.NameKey(e.name, e.group)
		seen[key]++
		if n := seen[key]; n > 1 {
			key += "#" + strconv.Itoa(n)
		}
		keys[i] = key
	}
	return keys
}

// clean makes text from a source fit to show: see textclean.Clean. It cuts
// s to maxTextLen bytes.
func clean(s string) string { return textclean.Clean(s, maxTextLen) }
