// SPDX-License-Identifier: AGPL-3.0-or-later

package library

import (
	"slices"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Reading a Stalker portal's films and series ahead (D204). A box shows a
// shelf a page at a time, and so asks a portal for the pages that its viewer
// scrolls through (D77). A player with an account's login takes whole lists
// at once, so the pages have to be there before it asks. The administrator
// picks the categories that players get, and the library reads those in the
// background, as slowly as a person who scrolls from page to page: one at a
// time, with a pause after each answer, and not at all while someone watches
// the portal or browses it. What was read is kept, so that after a restart it
// goes on where it was, and once a category was read whole, a day later its
// first page shows what is new.

const (
	// aheadPause is the pause after each page.
	aheadPause = 5 * time.Second
	// aheadRest is how long a portal is left alone after a page that could
	// not be read, and aheadRestAgain after the next one in a row.
	aheadRest      = 10 * time.Minute
	aheadRestAgain = time.Hour
	// aheadRound is how long after the last category was read the library
	// looks for those that are due again.
	aheadRound = time.Hour
	// aheadReread is how long after a category was read whole it may be
	// again because titles left it, which its first pages do not show.
	aheadReread = 7 * 24 * time.Hour
	// aheadWhole is how long after a category was read whole it is again in
	// any case, for what changed of its titles.
	aheadWhole = 30 * 24 * time.Hour
	// maxAheadPages caps the pages read of a category.
	maxAheadPages = maxTitles / store.PortalPageSize
)

// AheadEvery is about how long a page that is read ahead takes, with the
// pause after it, to tell how long the rest will.
const AheadEvery = aheadPause + time.Second

// ahead is how far reading a portal ahead is.
type ahead struct {
	running bool
	paused  bool      // someone watches the portal or browses it
	until   time.Time // when it goes on, if it is not running
	failure string    // why it stopped, "" if everything was read
	fails   int       // the pages in a row that could not be read
	changed bool      // what is picked changed while it was running
	// last are the categories whose page could not be read, which come
	// after the others, so that one that fails for good holds up none.
	last map[int64]bool
}

// Ahead returns what reading what is picked of a portal ahead does now.
func (l *Library) Ahead(sourceID int64) Lookup {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := l.aheads[sourceID]
	if k == nil || k.running {
		return Lookup{Paused: k != nil && k.paused}
	}
	return Lookup{Until: k.until, Failure: k.failure}
}

// AheadChanged has the library look soon for what to read of a portal, once
// the categories picked for players changed, unless it rests after a failure.
func (l *Library) AheadChanged(sourceID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if k := l.aheads[sourceID]; k != nil && k.failure == "" {
		k.until, k.changed = time.Time{}, k.running
	}
}

// startAheads starts reading ahead the portals that have categories picked, unless
// that runs or rests.
func (l *Library) startAheads() {
	if l.watched == nil {
		return
	}
	sources, err := l.store.AheadSources(l.base)
	if err != nil {
		if l.base.Err() == nil {
			l.log.Error("cannot read portals ahead", "error", err)
		}
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range sources {
		k := l.aheads[id]
		if k == nil {
			k = &ahead{last: map[int64]bool{}}
			l.aheads[id] = k
		}
		if l.base.Err() != nil || k.running || l.now().Before(k.until) {
			continue
		}
		k.running = true
		l.running.Add(1)
		go func() {
			defer l.running.Done()
			until, failure := l.readAhead(id, k)
			l.mu.Lock()
			if k.changed && failure == "" {
				until = time.Time{} // it may have ended before it saw the change
			}
			k.running, k.changed, k.paused, k.until, k.failure = false, false, false, until, failure
			l.mu.Unlock()
		}()
	}
	// One with nothing picked, and then something again, starts afresh.
	for id, k := range l.aheads {
		if !slices.Contains(sources, id) && !k.running {
			delete(l.aheads, id)
		}
	}
}

// readAhead reads a portal's categories and their pages until none is due,
// one cannot be read or nothing of it is picked any more. It returns when to go on, and why
// it stopped.
func (l *Library) readAhead(sourceID int64, k *ahead) (time.Time, string) {
	failed := func(err error) (time.Time, string) {
		if l.base.Err() != nil {
			return time.Time{}, ""
		}
		k.fails++
		rest := aheadRest
		if k.fails > 1 {
			rest = aheadRestAgain
		}
		l.log.Warn("reading a portal ahead rests after a failure", "source_id", sourceID, "for", rest, "error", err)
		return l.now().Add(rest), err.Error()
	}
	r := &aheadRun{l: l, source: sourceID, k: k}
	for {
		if !r.quiet() {
			return time.Time{}, ""
		}
		if err := l.readDueLists(sourceID); err != nil {
			return failed(err)
		}
		cat, err := r.next()
		if err != nil {
			return failed(err)
		}
		if cat == nil {
			if err := l.store.TidyPortal(l.base, sourceID, l.now()); err != nil {
				return failed(err)
			}
			return l.now().Add(aheadRound), ""
		}
		goOn, err := r.step(*cat)
		if err != nil {
			k.last[cat.ID] = true
			return failed(err)
		}
		if !goOn {
			return time.Time{}, ""
		}
	}
}

// aheadRun is a run of reading a portal ahead.
type aheadRun struct {
	l      *Library
	source int64
	k      *ahead
}

// quiet waits while someone uses the portal, and returns false once reading
// it ahead no longer has to be, or the library stops.
func (r *aheadRun) quiet() bool {
	return r.l.awaitQuietWhile(r.source, &r.k.paused, func() (bool, error) {
		sources, err := r.l.store.AheadSources(r.l.base)
		return slices.Contains(sources, r.source), err
	})
}

// next returns the category to read a page of now, nil if none is due: the
// first page of every category comes before the rest of any, so that each
// soon has something on it.
func (r *aheadRun) next() (*store.AheadCategory, error) {
	categories, err := r.l.store.AheadCategories(r.l.base, r.source)
	if err != nil {
		return nil, err
	}
	now := r.l.now()
	var best *store.AheadCategory
	rank := 0
	for i := range categories {
		c := &categories[i]
		n := 0
		switch {
		case c.At.IsZero() && !c.Begun:
			n = 4 // nothing of it was read yet
		case c.At.IsZero():
			n = 3
		case !c.From.IsZero(), now.Sub(c.Checked) >= ListTTL:
			n = 2 // it is being read again, or is looked at once a day
		default:
			continue
		}
		if r.k.last[c.ID] {
			n = 1
		}
		if n > rank {
			best, rank = c, n
		}
	}
	return best, nil
}

// step reads what is next of a category: a page of one that is read whole,
// or the first pages of one that was, for what is new. It returns false once
// nothing is left to read ahead or the library stops.
func (r *aheadRun) step(c store.AheadCategory) (bool, error) {
	l, now := r.l, r.l.now()
	switch {
	case c.At.IsZero() && c.From.IsZero():
		c.From = now
	case c.From.IsZero() && now.Sub(c.At) >= aheadWhole:
		c.From = now
	case c.From.IsZero():
		return r.check(c)
	default:
		return r.page(c)
	}
	if err := l.store.BeginAhead(l.base, c.ID, c.From); err != nil {
		return false, err
	}
	return r.page(c)
}

// page reads the next page of a category that is read whole, or ends it
// after the last.
func (r *aheadRun) page(c store.AheadCategory) (bool, error) {
	l := r.l
	p, err := l.store.NextAheadPage(l.base, c.ID, c.From)
	if err != nil {
		return false, err
	}
	again := false // the portal gave the first page again, as it does for any
	if p == 1 || (c.Total < 0 || (p-1)*store.PortalPageSize < c.Total) && p <= maxAheadPages {
		read, err := r.read(c, p)
		if err != nil {
			return false, err
		}
		if again = read.again; !again {
			return l.sleep(l.aheadPause), nil
		}
	}
	missing, err := l.store.FinishAhead(l.base, c.ID, l.now())
	if err != nil {
		return false, err
	}
	l.log.Info("read a portal's shelf ahead", "source_id", r.source, "shelf", c.Name, "total", c.Total, "pages", p-1, "missing", missing)
	return !again || l.sleep(l.aheadPause), nil
}

// check looks at the first page of a category that was read whole, the
// latest added first, and at the ones after it while they have new titles.
// If the portal then says that the category holds another number of titles
// than that explains, some left it, and it is read whole again, once a week
// at the most.
func (r *aheadRun) check(c store.AheadCategory) (bool, error) {
	l, began := r.l, r.l.now()
	for p := 1; p <= maxAheadPages; p++ {
		if p > 1 && !r.quiet() {
			return false, nil
		}
		read, err := r.read(c, p)
		if err != nil {
			return false, err
		}
		c.Expected += read.fresh
		if !l.sleep(l.aheadPause) {
			return false, nil
		}
		if read.again {
			break
		}
		more := read.fresh > 0 || read.Total > c.Expected && p < PortalPagesPerPart
		if more && read.Listed >= store.PortalPageSize && (read.Total == 0 || p*store.PortalPageSize < read.Total) {
			continue
		}
		known := read.Total > 0 || read.Listed < store.PortalPageSize
		if known && portalTotal(read.Page, p) != c.Expected && began.Sub(c.At) >= aheadReread {
			return true, l.store.BeginAhead(l.base, c.ID, began)
		}
		break
	}
	return true, l.store.SetAheadChecked(l.base, c.ID, l.now())
}

// read reads a page of a category.
func (r *aheadRun) read(c store.AheadCategory, p int) (portalRead, error) {
	read, err := r.l.readPortalPage(c.PortalCategory, p, true)
	if err == nil {
		r.k.fails = 0
		delete(r.k.last, c.ID)
	}
	return read, err
}
