// SPDX-License-Identifier: AGPL-3.0-or-later

package library

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// lookupPanel is a fictional panel whose films, but for one, have no poster
// in its lists. It keeps what it was asked, in order.
type lookupPanel struct {
	*httptest.Server
	mu     sync.Mutex
	asked  []string // the IDs of the films whose details were asked for
	lists  int
	fail   bool // answers for details are 503
	during func(id string)
}

func (p *lookupPanel) films() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

func (p *lookupPanel) listed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lists
}

const img = "http://img.example/"

func newLookupPanel(t *testing.T, films int) *lookupPanel {
	t.Helper()
	p := &lookupPanel{}
	details := map[string]string{
		"1": `{"info":{"cover_big":"` + img + `1.jpg"}}`,
		"2": `{"info":{"cover_big":"` + img + `2-gone.jpg","movie_image":"` + img + `2.jpg"}}`,
		"3": `{"info":{"cover_big":"` + img + `3-gone.jpg"}}`,
		"4": `{"info":[],"movie_data":[]}`, // the panel knows nothing of it
	}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query(); q.Get("action") {
		case "get_vod_streams":
			p.mu.Lock()
			p.lists++
			p.mu.Unlock()
			list := []string{`{"stream_id":100,"name":"With a poster","added":"1600000000","category_id":"1","stream_icon":"` + img + `100.jpg"}`}
			for i := range films {
				list = append(list, fmt.Sprintf(`{"stream_id":%d,"name":"Film %d","added":"%d","category_id":"1"}`, i+1, i+1, 1600000000-i))
			}
			_, _ = io.WriteString(w, "["+strings.Join(list, ",")+"]")
		case "get_vod_categories":
			_, _ = io.WriteString(w, `[{"category_id":"1","category_name":"More"}]`)
		case "get_vod_info":
			id := q.Get("vod_id")
			p.mu.Lock()
			p.asked = append(p.asked, id)
			fail, during := p.fail, p.during
			p.mu.Unlock()
			if during != nil {
				during(id)
			}
			if fail {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			reply := details[id]
			if reply == "" {
				reply = `{"info":{"plot":"Made up."}}`
			}
			_, _ = io.WriteString(w, reply)
		default:
			_, _ = io.WriteString(w, "[]")
		}
	}))
	t.Cleanup(p.Close)
	return p
}

// madePictures has every picture but those whose address says that they are
// gone.
type madePictures struct {
	mu    sync.Mutex
	asked []string
}

func (m *madePictures) Load(_ context.Context, address, userAgent string, _ bool) (bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, strings.TrimPrefix(address, img)+" as "+userAgent)
	return !strings.Contains(address, "gone"), true
}

type lookupRig struct {
	l        *Library
	st       *store.Store
	src      int64
	logs     *syncBuffer
	pictures *madePictures
	mu       sync.Mutex
	watching bool
	now      time.Time
}

func (r *lookupRig) watch(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.watching = on
}

func (r *lookupRig) pass(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

// newLookupRig returns a library that looks for lookups to start every few
// milliseconds, by a clock that a test moves.
func newLookupRig(t *testing.T, p *lookupPanel) *lookupRig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(secrets.NewRandomBox())
	t.Cleanup(func() { _ = st.Close() })
	r := &lookupRig{st: st, logs: &syncBuffer{}, pictures: &madePictures{}, now: time.Now()}
	if r.src, err = st.AddSource(ctx, source.Settings{Name: "main", Type: source.TypeXtream, URL: p.URL, Username: "viewer",
		Password: password, UserAgent: "Box/1.0"}); err != nil {
		t.Fatal(err)
	}
	r.l = New(st, slog.New(slog.NewTextHandler(r.logs, nil)), "test")
	r.l.now = func() time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.now
	}
	r.l.lookupPause, r.l.lookupQuiet, r.l.lookupsEvery = time.Millisecond, 5*time.Millisecond, 5*time.Millisecond
	r.l.UseLookups(r.pictures, func(id int64) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return id == r.src && r.watching
	})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		r.l.Run(runCtx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return r
}

func (r *lookupRig) counts(t *testing.T) store.LookupCounts {
	t.Helper()
	n, err := r.st.LookupCounts(context.Background(), r.src, r.l.now().Add(-LookupAgain))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestLookUpPosters turns the lookup of a source's posters on, and checks
// that each film without one is asked about once, in the list's order, that
// what is found is fetched and shown, and that it goes on a week later.
func TestLookUpPosters(t *testing.T) {
	ctx := context.Background()
	p := newLookupPanel(t, 5)
	r := newLookupRig(t, p)
	time.Sleep(30 * time.Millisecond)
	if p.films() != nil || p.listed() != 0 {
		t.Fatalf("asked %v before it was turned on", p.films())
	}
	if err := r.st.SetPosterLookup(ctx, r.src, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !r.l.Lookup(r.src).Until.IsZero() })
	if got := p.films(); !slices.Equal(got, []string{"1", "2", "3", "4", "5"}) {
		t.Errorf("asked about %v", got)
	}
	if want := []string{"1.jpg as Box/1.0", "2-gone.jpg as Box/1.0", "2.jpg as Box/1.0", "3-gone.jpg as Box/1.0"}; !slices.Equal(r.pictures.asked, want) {
		t.Errorf("fetched %q, want %q", r.pictures.asked, want)
	}
	if got := r.counts(t); got != (store.LookupCounts{Asked: 5, Found: 2}) {
		t.Errorf("counts %+v", got)
	}
	for name, want := range map[string]string{"Film 1": img + "1.jpg", "Film 2": img + "2.jpg", "Film 5": "", "With a poster": img + "100.jpg"} {
		if got := rowNamed(t, r.st, store.KindMovie, name).Poster; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if s := r.l.Lookup(r.src); s.Failure != "" || !s.Until.Equal(r.l.now().Add(lookupRound)) {
		t.Errorf("at rest: %+v", s)
	}
	if !strings.Contains(r.logs.String(), "asked=5 found=2") || strings.Contains(r.logs.String(), "img.example") {
		t.Errorf("log %s", r.logs)
	}

	// Six hours later the lists are gone through again, and nothing is due;
	// a week later those without a poster are.
	r.pass(lookupRound)
	waitFor(t, func() bool { return r.l.Lookup(r.src).Until.After(r.l.now()) })
	if got := p.films(); len(got) != 5 {
		t.Errorf("asked again after hours: %v", got)
	}
	r.pass(LookupAgain)
	waitFor(t, func() bool { return len(p.films()) == 8 && r.l.Lookup(r.src).Until.After(r.l.now()) })
	if got := p.films()[5:]; !slices.Equal(got, []string{"3", "4", "5"}) {
		t.Errorf("a week later, asked about %v", got)
	}
	if p.listed() != 2 {
		t.Errorf("read the list %d times, want once more once it was old", p.listed())
	}
}

// TestLookupRests checks that a failure stops the lookup for an hour, and
// leaves the film that it was about alone for a week.
func TestLookupRests(t *testing.T) {
	p := newLookupPanel(t, 3)
	p.fail = true
	r := newLookupRig(t, p)
	if err := r.st.SetPosterLookup(context.Background(), r.src, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return r.l.Lookup(r.src).Failure != "" })
	time.Sleep(30 * time.Millisecond)
	if got := p.films(); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("asked about %v", got)
	}
	if s := r.l.Lookup(r.src); !s.Until.Equal(r.l.now().Add(lookupRest)) || strings.Contains(s.Failure, password) {
		t.Errorf("rests until %v, %q", s.Until, s.Failure)
	}
	p.mu.Lock()
	p.fail = false
	p.mu.Unlock()
	r.pass(lookupRest)
	waitFor(t, func() bool { s := r.l.Lookup(r.src); return s.Failure == "" && s.Until.After(r.l.now()) })
	if got := p.films(); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("an hour later, asked about %v", got)
	}
}

// TestLookupWaits checks that the lookup leaves a source alone while someone
// watches it or opens its titles, that a film that a device opened is not
// asked about, and that turning it off stops it.
func TestLookupWaits(t *testing.T) {
	ctx := context.Background()
	p := newLookupPanel(t, 4)
	r := newLookupRig(t, p)
	if _, err := r.l.Want(ctx, store.KindMovie, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	r.watch(true)
	if err := r.st.SetPosterLookup(ctx, r.src, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return r.l.Lookup(r.src).Paused })
	time.Sleep(30 * time.Millisecond)
	if got := p.films(); got != nil {
		t.Fatalf("asked about %v while someone watches", got)
	}

	// A device opens the first film just as the watching ends.
	if _, err := r.l.Open(ctx, rowNamed(t, r.st, store.KindMovie, "Film 1").ID); err != nil {
		t.Fatal(err)
	}
	r.watch(false)
	time.Sleep(30 * time.Millisecond)
	if got := p.films(); !slices.Equal(got, []string{"1"}) || !r.l.Lookup(r.src).Paused {
		t.Fatalf("asked about %v just after a device opened a film", got)
	}

	// Turned off while it asks about the third.
	p.mu.Lock()
	p.during = func(id string) {
		if id == "3" {
			_ = r.st.SetPosterLookup(ctx, r.src, false)
		}
	}
	p.mu.Unlock()
	r.pass(lookupQuiet)
	waitFor(t, func() bool { return len(p.films()) == 3 })
	time.Sleep(30 * time.Millisecond)
	if got := p.films(); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("asked about %v, want none after it was turned off", got)
	}
	// The third's answer is noted a moment after it was given.
	waitFor(t, func() bool { n := r.counts(t); return n.Asked == 2 && n.Left == 1 })
	if err := r.st.SetPosterLookup(ctx, r.src, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(p.films()) == 4 })
}
