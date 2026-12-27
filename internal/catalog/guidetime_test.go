// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
)

// guideSource is a source of one channel and its guide, which counts the
// reads of each and can refuse either.
type guideSource struct {
	lists, guides     atomic.Int64
	noLists, noGuides atomic.Bool
}

func (g *guideSource) serve(t *testing.T) string {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/list.m3u", func(w http.ResponseWriter, _ *http.Request) {
		g.lists.Add(1)
		if g.noLists.Load() {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "#EXTM3U url-tvg=\""+srv.URL+"/guide.xml\"\n#EXTINF:-1 tvg-id=\"alpha.example\",Alpha\nhttp://streams.example/a.ts\n")
	})
	mux.HandleFunc("/guide.xml", func(w http.ResponseWriter, _ *http.Request) {
		g.guides.Add(1)
		if g.noGuides.Load() {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `<tv><channel id="alpha.example"><display-name>Alpha</display-name></channel></tv>`)
	})
	return srv.URL + "/list.m3u"
}

// loops runs the loop of a source at address that is read again after
// refresh, until the test ends, and returns the source's ID.
func (h *harness) loops(address string, refresh time.Duration) int64 {
	h.t.Helper()
	settings := source.Settings{Name: "guided", Type: source.TypeM3U, URL: address, Refresh: time.Hour,
		MaxConnections: 1, Numbers: source.NumbersPlaylist}
	id, err := h.store.AddSource(context.Background(), settings)
	if err != nil {
		h.t.Fatal(err)
	}
	settings.Refresh = refresh
	h.r.firstRetry = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	h.r.base = ctx
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.r.loop(ctx, settings, id)
	}()
	h.t.Cleanup(func() { cancel(); <-done; h.r.background.Wait() })
	return id
}

// A source's guide is read on its own time, however seldom the channels are.
func TestGuideBetweenRefreshes(t *testing.T) {
	h := newHarness(t)
	h.r.guide.Interval = time.Second
	// The time of a read is kept in whole seconds, so one that a second's
	// end falls into is due again at once here, which the loop takes for a
	// failure.
	h.r.guide.Retry = time.Second
	g := &guideSource{}
	h.loops(g.serve(t), 24*time.Hour)
	waitFor(t, "three reads of the guide", func() bool { return g.guides.Load() >= 3 })
	if n := g.lists.Load(); n != 1 {
		t.Errorf("the channels were read %d times", n)
	}
}

// A guide that could not be read is asked for again after the time for that,
// not at the next refresh of the channels.
func TestGuideAgainAfterAFailure(t *testing.T) {
	h := newHarness(t)
	h.r.guide.Retry = time.Second
	g := &guideSource{}
	g.noGuides.Store(true)
	h.loops(g.serve(t), 24*time.Hour)
	waitFor(t, "a read of the guide that fails", func() bool { return g.guides.Load() == 1 })
	g.noGuides.Store(false)
	waitFor(t, "a second read of the guide", func() bool { return g.guides.Load() == 2 })
	time.Sleep(1500 * time.Millisecond)
	if n := g.guides.Load(); n != 2 {
		t.Errorf("a guide that was read was asked for again: %d reads", n)
	}
	if n := g.lists.Load(); n != 1 {
		t.Errorf("the channels were read %d times", n)
	}
}

// The same goes for a read that somebody asked for, between two that the
// source's loop makes.
func TestGuideAgainAfterAFailureByHand(t *testing.T) {
	h := newHarness(t)
	h.r.guide.Retry = time.Second
	g := &guideSource{}
	id := h.loops(g.serve(t), 24*time.Hour)
	waitFor(t, "the guide's first read", func() bool {
		s, err := h.store.SourceGuide(context.Background(), id)
		return err == nil && !s.ReadAt.IsZero()
	})
	time.Sleep(200 * time.Millisecond) // the loop works out when the next is due
	g.noGuides.Store(true)
	if _, err := h.r.ReadGuideNow(context.Background(), id); err == nil {
		t.Fatal("a guide that is not there was read")
	}
	g.noGuides.Store(false)
	waitFor(t, "a third read of the guide", func() bool { return g.guides.Load() == 3 })
}

// A guide whose read the database will not record is not asked for again and
// again.
func TestGuideThatCannotBeRecorded(t *testing.T) {
	h := newHarness(t)
	db, err := sql.Open("sqlite3", "file:"+h.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TRIGGER unrecorded BEFORE UPDATE OF read_at ON source_guides
		BEGIN SELECT RAISE(ABORT, 'made up'); END`); err != nil {
		t.Fatal(err)
	}
	h.r.guide.Retry = time.Second
	g := &guideSource{}
	h.loops(g.serve(t), 24*time.Hour)
	waitFor(t, "a read of the guide", func() bool { return g.guides.Load() == 1 })
	time.Sleep(500 * time.Millisecond) // twenty-five times firstRetry
	if n := g.guides.Load(); n != 1 {
		t.Errorf("the guide was read %d times within half a second", n)
	}
	waitFor(t, "a second read, once it is time", func() bool { return g.guides.Load() == 2 })
}

// While the channels cannot be read, their guide waits for them, but not for
// ever.
func TestGuideWhileTheChannelsFail(t *testing.T) {
	h := newHarness(t)
	// The time of a read is kept in whole seconds, so the guide is due again
	// one to two seconds after it: once the channels fail, and before their
	// guide stops waiting for them.
	h.r.guide.Interval = 2 * time.Second
	h.r.guide.Retry = 3 * time.Second
	g := &guideSource{}
	h.loops(g.serve(t), 50*time.Millisecond)
	waitFor(t, "the guide", func() bool { return g.guides.Load() == 1 })
	g.noLists.Store(true)
	before := g.lists.Load()
	waitFor(t, "a refresh that fails", func() bool { return g.lists.Load() > before })
	failed := time.Now()
	waitFor(t, "the guide without the channels", func() bool { return g.guides.Load() == 2 })
	if d := time.Since(failed); d < 2500*time.Millisecond {
		t.Errorf("the guide was read %v after the channels failed", d)
	}
}
