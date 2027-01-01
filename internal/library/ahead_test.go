// SPDX-License-Identifier: AGPL-3.0-or-later

package library

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/adapters/stalker"
	"overscan.gureet.ca/internal/adapters/stalker/stalkertest"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// aheadRig is a fictional portal, whose films a test changes, and a library
// that reads it ahead by a clock that the test moves.
type aheadRig struct {
	t    *testing.T
	p    *stalkertest.Portal
	st   *store.Store
	l    *Library
	src  int64
	logs *syncBuffer
	stop func()

	mu       sync.Mutex
	films    map[string][]stalkertest.Film // by category
	now      time.Time
	watching bool
	failing  string // the page that the portal fails on
}

// made returns n fictional films with IDs from first, the latest added
// first.
func made(category string, first, n int) []stalkertest.Film {
	out := make([]stalkertest.Film, n)
	for i := range out {
		out[i] = stalkertest.Film{ID: fmt.Sprint(first + i), Name: fmt.Sprintf("Film %d", first+i), Category: category}
	}
	return out
}

// newAheadRig has 30 films in Drama, three pages, and 15 in Comedy, two, and
// a series module with one page, each picked for players but for the keys in
// not. Nothing reads them until start.
func newAheadRig(t *testing.T, not ...string) *aheadRig {
	t.Helper()
	r := &aheadRig{t: t, p: stalkertest.New(t), now: time.Now(), films: map[string][]stalkertest.Film{
		"1": made("1", 5001, 30), "2": made("2", 6001, 15)}}
	r.p.Catalogue = func(category string) []stalkertest.Film {
		r.mu.Lock()
		defer r.mu.Unlock()
		return slices.Clone(r.films[category])
	}
	r.p.FailPage = func(page string) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return page == r.failing
	}
	ctx := context.Background()
	var err error
	if r.st, err = store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	r.st.UseKey(secrets.NewRandomBox())
	t.Cleanup(func() { _ = r.st.Close() })
	if r.src, err = r.st.AddSource(ctx, source.Settings{Name: "portal", Type: source.TypeStalker,
		URL: r.p.URL + "/stalker_portal/c/", Device: source.Device{MAC: stalkertest.MAC}}); err != nil {
		t.Fatal(err)
	}
	// The names of the categories come first, as the admin's page asks for
	// them.
	l := New(r.st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	l.UseStalker(stalker.NewPool(nil))
	for _, kind := range []string{store.KindMovie, store.KindSeries} {
		if err := l.ReadList(ctx, r.src, kind); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"vod:1", "vod:2", "series:5"} {
		r.pick(key, !slices.Contains(not, key))
	}
	return r
}

// pick picks a category for players, or leaves it out again.
func (r *aheadRig) pick(key string, on bool) {
	r.t.Helper()
	kind := store.KindMovie
	if strings.HasPrefix(key, "series:") {
		kind = store.KindSeries
	}
	if _, err := r.st.PickAhead(context.Background(), r.src, kind, map[string]bool{key: on}); err != nil {
		r.t.Fatal(err)
	}
}

// start runs a library, until the rig's stop, which stands for a restart if
// start is called again.
func (r *aheadRig) start() {
	r.logs = &syncBuffer{}
	r.l = New(r.st, slog.New(slog.NewTextHandler(r.logs, nil)), "test")
	r.l.UseStalker(stalker.NewPool(nil))
	r.l.now = func() time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.now
	}
	r.l.aheadPause, r.l.lookupQuiet, r.l.lookupsEvery = time.Millisecond, 5*time.Millisecond, 5*time.Millisecond
	r.l.UseLookups(nil, func(id int64) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return id == r.src && r.watching
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l := r.l
	go func() {
		l.Run(ctx)
		close(done)
	}()
	r.stop = sync.OnceFunc(func() {
		cancel()
		<-done
	})
	r.t.Cleanup(r.stop)
}

func (r *aheadRig) set(change func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change()
}

// rested waits until the reading rests, after the time now.
func (r *aheadRig) rested() Lookup {
	r.t.Helper()
	waitFor(r.t, func() bool { return r.l.Ahead(r.src).Until.After(r.l.now()) })
	return r.l.Ahead(r.src)
}

// pass moves the clock on, waits until the reading rests again, and returns
// the pages that the portal was asked for meanwhile.
func (r *aheadRig) pass(d time.Duration) []string {
	r.t.Helper()
	before := len(r.p.Pages())
	r.set(func() { r.now = r.now.Add(d) })
	r.rested()
	return r.p.Pages()[before:]
}

// listed returns the names of the films or series that devices see.
func (r *aheadRig) listed(kind string) []string {
	r.t.Helper()
	var out []string
	if err := r.st.EachTitle(context.Background(), kind, 0, false, store.EverySource, func(t store.TitleListing) error {
		out = append(out, t.Name)
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *aheadRig) counts() store.AheadCounts {
	r.t.Helper()
	n, err := r.st.AheadCounts(context.Background(), r.src)
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

func wantPages(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: asked for %q, want %q", what, got, want)
	}
}

// TestReadAhead reads a portal's films and series with no device asking: the
// first page of each category first, each page once. A day later it looks
// only at what is new, and a week later reads again a category that lost a
// film.
func TestReadAhead(t *testing.T) {
	r := newAheadRig(t)
	r.start()
	if s := r.rested(); s.Failure != "" {
		t.Fatalf("at rest: %+v", s)
	}
	wantPages(t, "the first time", r.p.Pages(), "vod:1/1", "series:5/1", "vod:2/1", "vod:1/2", "vod:1/3", "vod:2/2")
	if n := r.counts(); n != (store.AheadCounts{Picked: 3, Categories: 3, Whole: 3, Titles: 47}) {
		t.Errorf("counts %+v", n)
	}
	if films, series := r.listed(store.KindMovie), r.listed(store.KindSeries); len(films) != 45 || len(series) != 2 {
		t.Errorf("%d films, series %q", len(films), series)
	}
	wantPages(t, "an hour later", r.pass(2*time.Hour))

	// Nothing new: one page of each category. Two new films: the page after
	// theirs too, to see that there are no more.
	wantPages(t, "a day later", r.pass(ListTTL), "vod:1/1", "series:5/1", "vod:2/1")
	r.set(func() { r.films["1"] = append(made("1", 4001, 2), r.films["1"]...) })
	wantPages(t, "with new films", r.pass(ListTTL), "vod:1/1", "vod:1/2", "series:5/1", "vod:2/1")
	if films := r.listed(store.KindMovie); len(films) != 47 || !slices.Contains(films, "Film 4002") {
		t.Errorf("%d films %q", len(films), films)
	}

	// One leaves Comedy's second page: its first page shows only that the
	// category is shorter, which has it read whole once a week is over.
	r.set(func() { r.films["2"] = r.films["2"][:14] })
	wantPages(t, "with one less", r.pass(ListTTL), "vod:1/1", "series:5/1", "vod:2/1")
	if films := r.listed(store.KindMovie); len(films) != 47 {
		t.Errorf("before it is read again, %d films", len(films))
	}
	wantPages(t, "a week later", r.pass(aheadReread), "vod:1/1", "series:5/1", "vod:2/1")
	if films := r.listed(store.KindMovie); len(films) != 46 || slices.Contains(films, "Film 6015") {
		t.Errorf("once it is, %d films %q", len(films), films)
	}
	if n := r.counts(); n.Titles != 48 || n.Whole != 3 || n.Pages != 0 {
		t.Errorf("counts %+v", n)
	}

	// A month after the first time everything is read again.
	got := r.pass(aheadWhole)
	slices.Sort(got)
	wantPages(t, "a month later", got, "series:5/1", "vod:1/1", "vod:1/2", "vod:1/3", "vod:2/1")
	if strings.Contains(r.logs.String(), r.p.URL) {
		t.Errorf("the log shows the portal's address: %s", r.logs)
	}
}

// TestReadAheadGoesOn checks that a restart goes on where the reading was,
// that it waits while someone watches the portal, and that it ends for good
// once nothing is picked.
func TestReadAheadGoesOn(t *testing.T) {
	ctx := context.Background()
	r := newAheadRig(t)
	r.set(func() { r.watching = true })
	r.start()
	waitFor(t, func() bool { return r.l.Ahead(r.src).Paused })
	if got := r.p.Pages(); len(got) != 0 {
		t.Fatalf("asked for %q while someone watches", got)
	}
	// A box reads Comedy.
	comedy := portalShelves(t, r.l, r.st, store.KindMovie)["Comedy"]
	if _, err := r.l.PortalPart(ctx, comedy, 0, 15); err != nil {
		t.Fatal(err)
	}
	r.set(func() { r.failing, r.watching, r.now = "vod:1/3", false, r.now.Add(time.Minute) })
	if s := r.rested(); !strings.Contains(s.Failure, "503") || !s.Until.Equal(r.l.now().Add(aheadRest)) {
		t.Errorf("after a failure: %+v", s)
	}
	wantPages(t, "until the failure", r.p.Pages(), "vod:2/1", "vod:2/2", "vod:1/1", "series:5/1", "vod:2/1", "vod:1/2", "vod:1/3")
	if n := r.counts(); n.Pages != 2 || n.Categories != 3 {
		t.Errorf("counts %+v", n)
	}
	// The other categories are done before it is tried again, and once it
	// fails twice with nothing else left, the rest is longer.
	wantPages(t, "after the rest", r.pass(aheadRest), "vod:2/2", "vod:1/3")
	wantPages(t, "after another", r.pass(aheadRest), "vod:1/3")
	if s := r.l.Ahead(r.src); !s.Until.Equal(r.l.now().Add(aheadRestAgain)) {
		t.Errorf("after the second: %+v", s)
	}
	if n := r.counts(); n.Whole != 2 {
		t.Errorf("counts %+v", n)
	}

	r.stop()
	r.set(func() { r.failing = "" })
	before := len(r.p.Pages())
	r.start()
	r.rested()
	wantPages(t, "after a restart", r.p.Pages()[before:], "vod:1/3")
	if films := r.listed(store.KindMovie); len(films) != 45 {
		t.Errorf("%d films", len(films))
	}

	for _, key := range []string{"vod:1", "vod:2", "series:5"} {
		r.pick(key, false)
	}
	before = len(r.p.Pages())
	r.set(func() { r.now = r.now.Add(2 * ListTTL) })
	time.Sleep(50 * time.Millisecond)
	wantPages(t, "with nothing picked", r.p.Pages()[before:])
}

// TestReadAheadPicks checks that nothing is read until a category is picked,
// and then only that one; that another that is picked later does not wait
// for the next round; and that what a box does on other shelves takes
// nothing from a picked one.
func TestReadAheadPicks(t *testing.T) {
	ctx := context.Background()
	r := newAheadRig(t, "vod:1", "vod:2", "series:5")
	r.set(func() { r.films["1"] = append(slices.Clone(r.films["2"][:3]), r.films["1"]...) })
	r.start()
	time.Sleep(50 * time.Millisecond)
	if n := r.counts(); len(r.p.Pages()) != 0 || n != (store.AheadCounts{}) {
		t.Fatalf("with nothing picked, asked for %q; counts %+v", r.p.Pages(), n)
	}
	r.pick("vod:2", true)
	r.l.AheadChanged(r.src)
	r.rested()
	wantPages(t, "with Comedy picked", r.p.Pages(), "vod:2/1", "vod:2/2")
	before := len(r.p.Pages())
	r.pick("series:5", true)
	r.l.AheadChanged(r.src)
	waitFor(t, func() bool { return r.counts().Whole == 2 })
	wantPages(t, "with a category of series too", r.p.Pages()[before:], "series:5/1")

	// A box browses Drama, which has three of Comedy's films.
	shelves := portalShelves(t, r.l, r.st, store.KindMovie)
	if _, err := r.l.PortalPart(ctx, shelves["Drama"], 0, 14); err != nil {
		t.Fatal(err)
	}
	comedy := func() (n int) {
		t.Helper()
		if err := r.st.EachTitle(ctx, store.KindMovie, shelves["Comedy"].ID, false, store.EverySource, func(store.TitleListing) error {
			n++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := comedy(); n != 15 || r.counts().Titles != 17 {
		t.Errorf("after a box on Drama, Comedy has %d films; counts %+v", n, r.counts())
	}
	// Once the category is read whole again they are there still, and a film
	// that left Drama stays for Comedy.
	r.pick("vod:1", true)
	r.set(func() { r.now = r.now.Add(time.Minute) }) // the box is done
	r.l.AheadChanged(r.src)
	waitFor(t, func() bool { return r.counts().Whole == 3 })
	r.set(func() { r.films["1"] = r.films["1"][3:] })
	r.pass(aheadWhole)
	if n := comedy(); n != 15 || r.counts().Titles != 47 {
		t.Errorf("once they left Drama, Comedy has %d films; counts %+v", n, r.counts())
	}
}

// TestReadAheadBesideBoxes checks that reading ahead leaves a film on the
// shelf where it has its place, and that a box that opens the other shelf
// finds it there all the same.
func TestReadAheadBesideBoxes(t *testing.T) {
	ctx := context.Background()
	r := newAheadRig(t)
	r.set(func() { r.films["2"] = append(slices.Clone(r.films["1"][:2]), r.films["2"][:5]...) })
	r.start()
	r.rested()
	if films := r.listed(store.KindMovie); len(films) != 35 {
		t.Errorf("%d films", len(films))
	}
	shelves := portalShelves(t, r.l, r.st, store.KindMovie)
	before := len(r.p.Pages())
	part, err := r.l.PortalPart(ctx, shelves["Drama"], 0, 14)
	if err != nil || len(part.Titles) != 14 {
		t.Errorf("Drama: %q, %v", partNames(part), err)
	}
	wantPages(t, "a box on a shelf read ahead", r.p.Pages()[before:])
	part, err = r.l.PortalPart(ctx, shelves["Comedy"], 0, 14)
	if err != nil || len(part.Titles) != 7 || part.Titles[0].Name != "Film 5001" {
		t.Errorf("Comedy: %q, %v", partNames(part), err)
	}
	wantPages(t, "a box on a shelf that lacks some", r.p.Pages()[before:], "vod:2/1")
}

// TestReadAheadOddPortals reads portals that do not say how many films they
// have, or that give the same page whatever they are asked for.
func TestReadAheadOddPortals(t *testing.T) {
	for name, tc := range map[string]struct {
		noTotals, noPages bool
		films             int
		most              int // the requests for Drama at the most
	}{
		"no totals":                  {true, false, 45, 3},
		"no totals, and a page only": {true, true, 28, 2},
		"a page only":                {false, true, 28, 2},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAheadRig(t)
			r.p.NoTotals, r.p.NoPages = tc.noTotals, tc.noPages
			r.start()
			r.rested()
			if films := r.listed(store.KindMovie); len(films) != tc.films {
				t.Errorf("%d films, want %d", len(films), tc.films)
			}
			drama := 0
			for _, p := range r.p.Pages() {
				if strings.HasPrefix(p, "vod:1/") {
					drama++
				}
			}
			if n := r.counts(); drama > tc.most || n.Whole != 3 {
				t.Errorf("asked for Drama %d times; counts %+v", drama, n)
			}
			if got := r.pass(ListTTL); len(got) > 6 {
				t.Errorf("a day later, asked for %q", got)
			}
		})
	}
}
