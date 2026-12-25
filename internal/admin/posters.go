// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Looking up the posters of an Xtream source in the background (D183): a
// switch on the source's card, off at first, and how far the lookup is.

// Lookups says what the lookup of a source's posters does now; the library
// does.
type Lookups interface {
	Lookup(sourceID int64) library.Lookup
}

// UseLookups gives the admin what looks up the posters of the sources that
// it is turned on for.
func (a *Admin) UseLookups(l Lookups) { a.lookups = l }

// posterLookup is how far the lookup of a source's posters is.
type posterLookup struct {
	store.LookupCounts
	library.Lookup
}

// posterLookupOf returns how far the lookup of a source's posters is, nil
// while it is off.
func (a *Admin) posterLookupOf(ctx context.Context, src store.Source) (*posterLookup, error) {
	if !src.PosterLookup {
		return nil, nil
	}
	n, err := a.store.LookupCounts(ctx, src.ID, a.now().Add(-library.LookupAgain))
	if err != nil {
		return nil, err
	}
	out := &posterLookup{LookupCounts: n}
	if a.lookups != nil && src.Enabled {
		out.Lookup = a.lookups.Lookup(src.ID)
	}
	return out, nil
}

// posterLookups returns how far the lookups of the sources' posters are, by
// source, for those that they are on for.
func (a *Admin) posterLookups(ctx context.Context, srcs []store.Source) (map[int64]*posterLookup, error) {
	out := map[int64]*posterLookup{}
	for _, src := range srcs {
		p, err := a.posterLookupOf(ctx, src)
		if err != nil {
			return nil, err
		}
		if p != nil {
			out[src.ID] = p
		}
	}
	return out, nil
}

// setPosterLookup turns the lookup of a source's posters on or off.
func (a *Admin) setPosterLookup(ctx context.Context, id int64, on bool) error {
	src, err := a.store.Source(ctx, id)
	if err != nil {
		return sourceError(err)
	}
	if src.Type != source.TypeXtream {
		if !on {
			return nil // as it is
		}
		return badEdit(http.StatusBadRequest, "bad_poster_lookup", "Only an Xtream server's posters can be looked up in the background.")
	}
	if err := a.store.SetPosterLookup(ctx, id, on); err != nil {
		return sourceError(err)
	}
	a.log.Info("the lookup of a source's posters set in the admin", "source_id", id, "on", on)
	return nil
}

// PostersLine says how far the lookup of the source's posters is, as in "120
// titles asked about, 90 posters found, 1,400 left."; "" while it is off.
func (r sourceRow) PostersLine() string {
	p := r.Posters
	switch {
	case p == nil:
		return ""
	case !r.Enabled:
		return "The lookup goes on once the source is on."
	case p.Lookup == library.Lookup{} && p.LookupCounts == store.LookupCounts{}:
		// Turned on just now, with lists that were not read yet.
		return "The lookup starts within a minute."
	}
	text := fmt.Sprintf("%s %s asked about, %s %s found, %s left.", count(p.Asked), plural(p.Asked, "title"),
		count(p.Found), plural(p.Found, "poster"), count(p.Left))
	switch {
	case p.Failure != "":
		return text + " The server failed, so the lookup goes on " + in(p.Until, r.Now) + ": " + p.Failure
	case p.Paused:
		return text + " It waits while someone uses the source."
	case p.Left == 0 && !p.Until.IsZero():
		return text + " It looks for new titles again " + in(p.Until, r.Now) + "."
	}
	return text
}

// in says when t is, seen from now, as in "in 40 minutes".
func in(t, now time.Time) string {
	d := t.Sub(now)
	switch {
	case d <= time.Minute:
		return "in a minute"
	case d < 2*time.Hour:
		n := int((d + time.Minute - 1) / time.Minute)
		return fmt.Sprintf("in %d minutes", n)
	}
	return fmt.Sprintf("in %d hours", int((d+30*time.Minute)/time.Hour))
}

// apiPosters is how far the lookup of a source's posters is.
type apiPosters struct {
	// None is counted while the source is off.
	Asked int `json:"asked"`
	Found int `json:"found"`
	Left  int `json:"left"`
	// Paused: someone uses the source.
	Paused bool `json:"paused"`
	// NextAt is when it goes on, after a failure or once every title was
	// asked about; nil while it runs.
	NextAt *string `json:"next_at"`
	Error  string  `json:"error"`
}

func postersBody(p *posterLookup) *apiPosters {
	if p == nil {
		return nil
	}
	out := &apiPosters{Asked: p.Asked, Found: p.Found, Left: p.Left, Paused: p.Paused, Error: p.Failure}
	if !p.Until.IsZero() {
		t := p.Until.UTC().Format("2006-01-02T15:04:05Z")
		out.NextAt = &t
	}
	return out
}
