// SPDX-License-Identifier: AGPL-3.0-or-later

package library

import (
	"context"
	"errors"
	"slices"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Looking up posters in the background (D183). Where the administrator
// turns it on for an Xtream server, the library reads the details of the
// films and series that have no poster of their own, as when a device opens
// them, so that the posters that they name are there before anyone scrolls
// to them. It asks as a person who opens one title after another would: one
// at a time, with a pause after each answer, and not at all while someone
// watches the source or opens its titles. A source that fails is left alone
// for an hour.

const (
	// lookupPause is the pause after each answer.
	lookupPause = 2 * time.Second
	// lookupRest is how long a source is left alone after it failed.
	lookupRest = time.Hour
	// LookupAgain is how long after a title's details were read it may be
	// asked about again, also if the source failed.
	LookupAgain = 7 * 24 * time.Hour
	// lookupRound is how long after the last title was asked about the
	// lists are gone through again.
	lookupRound = 6 * time.Hour
	// lookupQuiet is how long after someone opened one of the source's
	// titles the lookup goes on, and how often it looks whether someone
	// still watches.
	lookupQuiet = 30 * time.Second
	// lookupsEvery is how often the library looks for sources to start with.
	lookupsEvery = time.Minute
	// lookupBatch is how many titles are chosen at a time.
	lookupBatch = 100
)

// Pictures fetches the pictures of films and series, and keeps them.
type Pictures interface {
	// Load fetches the poster at address, unless it is kept, and reports
	// whether it is a picture that devices can be given. settled is false
	// if that could not be told now.
	Load(ctx context.Context, address, userAgent string, publicOnly bool) (loads, settled bool)
}

// UseLookups lets the library work in the background: it looks posters up,
// and fetches those that it finds with pictures; it reads portals ahead
// (D204); and it leaves a source alone while watched says that someone
// watches it. It is called before Run.
func (l *Library) UseLookups(pictures Pictures, watched func(sourceID int64) bool) {
	l.pictures, l.watched = pictures, watched
}

// lookup is how far the lookup of a source's posters is.
type lookup struct {
	running bool
	paused  bool      // someone watches the source or opens its titles
	until   time.Time // when it goes on, if it is not running
	failure string    // why it stopped, "" if it went through every title
}

// Lookup says what the lookup of a source's posters does now.
type Lookup struct {
	Paused bool
	// Until is when it goes on, after a failure or once every title was
	// asked about; zero while it runs.
	Until   time.Time
	Failure string
}

// Lookup returns what the lookup of a source's posters does now.
func (l *Library) Lookup(sourceID int64) Lookup {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := l.lookups[sourceID]
	if k == nil || k.running {
		return Lookup{Paused: k != nil && k.paused}
	}
	return Lookup{Until: k.until, Failure: k.failure}
}

// startLookups starts the lookups that are due: those of the sources that
// they are turned on for, unless they run or rest.
func (l *Library) startLookups() {
	if l.pictures == nil {
		return
	}
	sources, err := l.store.LookupSources(l.base)
	if err != nil {
		if l.base.Err() == nil {
			l.log.Error("cannot look posters up", "error", err)
		}
		return
	}
	on := map[int64]bool{}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, src := range sources {
		on[src.ID] = true
		k := l.lookups[src.ID]
		if l.base.Err() != nil || k != nil && (k.running || l.now().Before(k.until)) {
			continue
		}
		k = &lookup{running: true}
		l.lookups[src.ID] = k
		l.running.Add(1)
		go func() {
			defer l.running.Done()
			until, failure := l.lookUp(src, k)
			l.mu.Lock()
			*k = lookup{until: until, failure: failure}
			l.mu.Unlock()
		}()
	}
	// One that is turned off, and then on again, starts afresh.
	for id, k := range l.lookups {
		if !on[id] && !k.running {
			delete(l.lookups, id)
		}
	}
}

// lookUp asks a source about its titles without a poster until none is left,
// it fails or it is turned off. It returns when to go on, and why it failed.
func (l *Library) lookUp(src store.ArtSource, k *lookup) (time.Time, string) {
	asked, found := 0, 0
	defer func() {
		if asked > 0 {
			l.log.Info("looked a source's posters up", "source_id", src.ID, "asked", asked, "found", found)
		}
	}()
	for {
		if !l.awaitQuiet(src.ID, k) {
			return time.Time{}, ""
		}
		if err := l.readDueLists(src.ID); err != nil {
			return l.lookupFailed(src, err)
		}
		now := l.now()
		ids, err := l.store.LookupTitles(l.base, src.ID, now.Add(-LookupAgain), now, lookupBatch)
		if err != nil {
			return l.lookupFailed(src, err)
		}
		before := asked
		for _, id := range ids {
			if !l.awaitQuiet(src.ID, k) {
				return time.Time{}, ""
			}
			hit, did, err := l.lookUpTitle(src, id)
			if did {
				asked++
			}
			if hit {
				found++
			}
			if err != nil {
				return l.lookupFailed(src, err)
			}
			if did && !l.sleep(l.lookupPause) {
				return time.Time{}, ""
			}
		}
		if asked == before {
			return l.now().Add(lookupRound), "" // none was left to ask about
		}
	}
}

// readDueLists reads the lists of a source's films and series that are due,
// as when a device asks for them (D63), so that what the source added is
// looked up whether or not anyone browses.
func (l *Library) readDueLists(sourceID int64) error {
	for _, kind := range []string{store.KindMovie, store.KindSeries} {
		seen := l.endedReads()
		sources, reads, err := l.load(l.base, kind)
		if err != nil {
			return err
		}
		for _, src := range sources {
			if src.ID != sourceID {
				continue
			}
			p := l.startListSince(src, kind, l.listDue(src, reads[src.ID]), seen[listKey{src.ID, kind}])
			if p == nil {
				continue
			}
			select {
			case <-p.done:
			case <-l.base.Done():
				return l.base.Err()
			}
			if p.err != nil {
				return p.err
			}
		}
	}
	return nil
}

// lookupFailed returns when a lookup that failed goes on, and why it did.
func (l *Library) lookupFailed(src store.ArtSource, err error) (time.Time, string) {
	if l.base.Err() != nil {
		return time.Time{}, ""
	}
	l.log.Warn("the lookup of a source's posters rests after a failure", "source_id", src.ID, "for", lookupRest, "error", err)
	return l.now().Add(lookupRest), err.Error()
}

// sleep waits for d, and returns false if the library stops first.
func (l *Library) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-l.base.Done():
		return false
	}
}

// awaitQuiet waits while someone watches a source or opens its titles. It
// returns false once the lookup is turned off or the library stops.
func (l *Library) awaitQuiet(sourceID int64, k *lookup) bool {
	return l.awaitQuietWhile(sourceID, &k.paused, func() (bool, error) {
		sources, err := l.store.LookupSources(l.base)
		return slices.ContainsFunc(sources, func(src store.ArtSource) bool { return src.ID == sourceID }), err
	})
}

// awaitQuietWhile is awaitQuiet for work that goes on while on says so, and
// that waits while paused, under l.mu, says so.
func (l *Library) awaitQuietWhile(sourceID int64, paused *bool, on func() (bool, error)) bool {
	for {
		goOn, err := on()
		if err != nil {
			return false
		}
		busy := l.watched(sourceID)
		l.mu.Lock()
		busy = busy || l.now().Sub(l.openedAt[sourceID]) < lookupQuiet
		*paused = goOn && busy
		l.mu.Unlock()
		if !goOn || !busy {
			return goOn
		}
		if !l.sleep(l.lookupQuiet) {
			return false
		}
	}
}

// opening records that a device opens something of a source that has to be
// read.
func (l *Library) opening(sourceID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.openedAt[sourceID] = l.now()
}

// lookUpTitle asks a source for a title's details, and fetches the poster
// that they name, or their other one if that does not load. found reports
// whether the title now shows one of them, and asked whether the source was
// asked: not if the title is gone, or a device opened it since it was
// chosen. The error is why the source gave no answer.
func (l *Library) lookUpTitle(src store.ArtSource, id int64) (found, asked bool, err error) {
	t, err := l.store.Title(l.base, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if t.Details != nil && l.now().Sub(t.DetailsAt) < LookupAgain {
		return false, false, nil
	}
	p := l.startDetails(t)
	select {
	case <-p.done:
	case <-l.base.Done():
		return false, false, l.base.Err()
	}
	if l.base.Err() != nil {
		return false, false, l.base.Err()
	}
	if err := l.store.SetLookedUp(l.base, id, l.now()); err != nil {
		return false, true, err
	}
	switch {
	case errors.Is(p.err, errNoDetails):
		return false, true, nil // an answer: the source knows nothing of it
	case p.err != nil:
		return false, true, p.err
	}
	for range 2 { // details name two posters at the most
		if t, err = l.store.Title(l.base, id); errors.Is(err, store.ErrNotFound) {
			return false, true, nil
		} else if err != nil {
			return false, true, err
		}
		if d := t.Details; t.Poster == "" || d == nil || t.Poster != d.Poster && t.Poster != d.OtherPoster {
			return false, true, nil // they name none, or a placeholder
		}
		loads, settled := l.pictures.Load(l.base, t.Poster, src.UserAgent, src.PublicOnly)
		if loads || !settled {
			return loads, true, nil
		}
		if err := l.store.PictureFailed(l.base, src.ID, t.Poster, l.now()); err != nil {
			return false, true, err
		}
	}
	return false, true, nil
}
