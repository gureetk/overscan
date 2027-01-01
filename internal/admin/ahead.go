// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Reading categories of a Stalker portal ahead (D204): the administrator
// picks, on the page of its categories, those that players with an Xtream
// login get, and Overscan reads them in the background. Nothing is read
// until something is picked.

// Aheads reads the categories of portals that are picked for players; the
// library does.
type Aheads interface {
	// Ahead says what it does now with a source.
	Ahead(sourceID int64) library.Lookup
	// AheadChanged has it look soon at what is picked of a source.
	AheadChanged(sourceID int64)
}

// UseAheads gives the admin what reads portals ahead.
func (a *Admin) UseAheads(l Aheads) { a.aheads = l }

// portalListWait is how long the page of a portal's categories waits for
// their names, when it is the first to ask for them.
var portalListWait = 10 * time.Second

// libraryAhead is how far reading what is picked of a portal ahead is.
type libraryAhead struct {
	store.AheadCounts
	library.Lookup
}

// libraryAheadOf returns how far reading what is picked of a source ahead
// is, nil if nothing is.
func (a *Admin) libraryAheadOf(ctx context.Context, src store.Source) (*libraryAhead, error) {
	if src.Type != source.TypeStalker {
		return nil, nil
	}
	n, err := a.store.AheadCounts(ctx, src.ID)
	if err != nil || n.Picked == 0 {
		return nil, err
	}
	out := &libraryAhead{AheadCounts: n}
	if a.aheads != nil && src.Enabled {
		out.Lookup = a.aheads.Ahead(src.ID)
	}
	return out, nil
}

// libraryAheads returns how far reading ahead what is picked of the sources
// is, by source, for those with anything picked.
func (a *Admin) libraryAheads(ctx context.Context, srcs []store.Source) (map[int64]*libraryAhead, error) {
	out := map[int64]*libraryAhead{}
	for _, src := range srcs {
		p, err := a.libraryAheadOf(ctx, src)
		if err != nil {
			return nil, err
		}
		if p != nil {
			out[src.ID] = p
		}
	}
	return out, nil
}

// picksAhead reports whether categories of a kind can be picked for
// players: a portal's films and series, which come a page at a time. Other
// sources give their lists whole, and players get all of them.
func picksAhead(src store.Source, k categoryKind) bool {
	return src.Type == source.TypeStalker && k.Kind != store.KindLive
}

// pickAhead picks categories of a portal for players, or leaves them out
// again, by their keys.
func (a *Admin) pickAhead(ctx context.Context, src store.Source, k categoryKind, picks map[string]bool) error {
	if !picksAhead(src, k) {
		return badEdit(http.StatusBadRequest, "bad_ahead",
			"Only a Stalker portal's categories of films and series are picked for TV apps: of other sources, the apps get everything.")
	}
	n, err := a.store.PickAhead(ctx, src.ID, k.Kind, picks)
	if err != nil {
		return sourceError(err)
	}
	if n > 0 {
		a.log.Info("categories picked for players changed in the admin", "source", src.Name, "kind", k.Path, "changed", n)
		if a.aheads != nil {
			a.aheads.AheadChanged(src.ID)
		}
	}
	return nil
}

// aheadForm saves the categories of a portal picked for players, from the
// page of its categories.
func (a *Admin) aheadForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	src, err := a.store.Source(ctx, id)
	if err != nil {
		a.notFound(w, r)
		return
	}
	k, ok := kindOf(src, r.PostFormValue("kind"))
	if !ok || !picksAhead(src, k) {
		a.notFound(w, r)
		return
	}
	picks := formTicks(r.PostForm)
	if err := a.pickAhead(ctx, src, k, picks); err != nil {
		a.categoriesDone(w, r, s, k.Path, err, "")
		return
	}
	n := 0
	for _, on := range picks {
		if on {
			n++
		}
	}
	done := fmt.Sprintf("Saved: TV apps get %s %s of its %s", count(n), plural(n, "category"), k.Nouns)
	switch {
	case n == 0:
		done = fmt.Sprintf("Saved: TV apps get none of its %s", k.Nouns)
	case !src.Enabled:
		done += ". Overscan reads what it has not read yet once " + src.Name + " is on"
	default:
		done += ". Overscan starts on what it has not read yet within a minute"
	}
	a.categoriesDone(w, r, s, k.Path, nil, done+".")
}

// firstPortalList reads the names of a portal's categories for the page
// that shows them, if nothing did yet, so that they can be picked before any
// TV opened Movies or Series. It returns what to say if that did not work.
func (a *Admin) firstPortalList(ctx context.Context, src store.Source, k categoryKind) (string, error) {
	if !picksAhead(src, k) || !src.Enabled || a.lists == nil {
		return "", nil
	}
	counts, err := a.store.CategoryCounts(ctx)
	if err != nil || !counts[src.ID][k.Kind].LastRead.IsZero() {
		return "", err
	}
	wait, cancel := context.WithTimeout(ctx, portalListWait)
	defer cancel()
	if err = a.lists.ReadList(wait, src.ID, k.Kind); err == nil || wait.Err() != nil {
		return "", nil
	}
	var bad *editError
	if err = readError(err); errors.As(err, &bad) {
		return bad.text, nil
	}
	return "", err
}

// PickText says what a portal's category costs to read for players, or how
// far that is.
func (c categoryRow) PickText() string {
	titles := count(c.Titles) + " " + plural(c.Titles, "title")
	switch {
	case c.Ahead && c.Whole:
		return titles + ", all read"
	case c.Ahead && c.Titles >= 0:
		return fmt.Sprintf("%s of %s read", count(min(c.Read, c.Titles)), titles)
	case c.Ahead:
		return "Waiting to be read"
	case c.Titles < 0:
		return "Not counted yet"
	}
	return titles + ", " + toGo(readTime(c.Titles))
}

// readTime is how long reading a portal's category of so many titles takes.
func readTime(titles int) time.Duration {
	return time.Duration((titles+store.PortalPageSize-1)/store.PortalPageSize) * library.AheadEvery
}

// AheadLine says how far reading what is picked of the source for TV apps
// is, as in "1,200 titles so far, and 3 of 5 categories read whole. About 4
// hours to go."; "" if nothing is picked.
func (r sourceRow) AheadLine() string {
	p := r.Ahead
	switch {
	case p == nil:
		return ""
	case !r.Enabled:
		return "It goes on once the source is on."
	case p.Categories == 0:
		return "What you picked is hidden on the Library pages, or the source no longer brings it."
	}
	text := fmt.Sprintf("%s %s so far, and %s of %s categories read whole.", count(p.Titles), plural(p.Titles, "title"),
		count(p.Whole), count(p.Categories))
	if p.Whole == p.Categories {
		what := "All " + count(p.Categories) + " categories are"
		if p.Categories == 1 {
			what = "The category is"
		}
		text = fmt.Sprintf("%s read whole: %s %s.", what, count(p.Titles), plural(p.Titles, "title"))
	} else if p.Pages > 0 {
		text += " " + upperFirst(toGo(time.Duration(p.Pages)*library.AheadEvery)) + " to go."
	}
	switch {
	case p.Failure != "":
		return text + " The portal failed, so Overscan goes on " + in(p.Until, r.Now) + ": " + p.Failure
	case p.Paused:
		return text + " It waits while someone uses the source."
	case p.Whole == p.Categories:
		return text + " Overscan looks for new ones once a day."
	}
	return text
}

// toGo says about how long is left.
func toGo(d time.Duration) string {
	switch {
	case d < 2*time.Minute:
		return "about a minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("about %d minutes", int((d+30*time.Second)/time.Minute))
	}
	return fmt.Sprintf("about %d hours", int((d+30*time.Minute)/time.Hour))
}

// apiAhead is how far reading what is picked of a portal ahead is.
type apiAhead struct {
	Categories int `json:"categories"`
	Whole      int `json:"whole"`
	Titles     int `json:"titles"`
	PagesLeft  int `json:"pages_left"`
	// Paused: someone uses the source.
	Paused bool `json:"paused"`
	// NextAt is when it goes on, after a failure or once everything was
	// read; nil while it runs.
	NextAt *string `json:"next_at"`
	Error  string  `json:"error"`
}

func aheadBody(p *libraryAhead) *apiAhead {
	if p == nil {
		return nil
	}
	out := &apiAhead{Categories: p.Categories, Whole: p.Whole, Titles: p.Titles, PagesLeft: p.Pages, Paused: p.Paused, Error: p.Failure}
	if !p.Until.IsZero() {
		t := p.Until.UTC().Format("2006-01-02T15:04:05Z")
		out.NextAt = &t
	}
	return out
}
