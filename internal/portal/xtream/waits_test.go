// SPDX-License-Identifier: AGPL-3.0-or-later

package xtream

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// slowPanel is a fictional panel of one film and one series, whose name and
// whose answers a test holds back.
type slowPanel struct {
	*httptest.Server
	mu   sync.Mutex
	name string
	hold chan struct{} // answers wait until it is closed, if there is one
}

func newSlowPanel(t *testing.T, name string) *slowPanel {
	t.Helper()
	p := &slowPanel{name: name}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		name, hold := p.name, p.hold
		p.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		reply := map[string]string{
			"get_vod_categories":    `[{"category_id":"1","category_name":"More"}]`,
			"get_vod_streams":       fmt.Sprintf(`[{"stream_id":1,"name":"%s","category_id":"1"}]`, name),
			"get_series_categories": `[{"category_id":"1","category_name":"More"}]`,
			"get_series":            fmt.Sprintf(`[{"series_id":1,"name":"%s","category_id":"1"}]`, name),
			"get_vod_info":          `{"info":{"plot":"A made-up plot."}}`,
			"get_series_info":       `{"info":{"plot":"A made-up plot."},"episodes":{"1":[{"id":"11","episode_num":1,"title":"One"}]}}`,
		}[r.URL.Query().Get("action")]
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(p.Close)
	return p
}

// set names the panel's titles and holds its answers back from now on,
// until release.
func (p *slowPanel) set(name string) (release func()) {
	hold := make(chan struct{})
	p.mu.Lock()
	p.name, p.hold = name, hold
	p.mu.Unlock()
	return sync.OnceFunc(func() {
		p.mu.Lock()
		p.hold = nil
		p.mu.Unlock()
		close(hold)
	})
}

// titles returns the names in a list, and IDs by name.
func (h *harness) titles(action string) ([]string, map[string]int64) {
	h.t.Helper()
	var list []struct {
		Film   int64  `json:"stream_id"`
		Series int64  `json:"series_id"`
		Name   string `json:"name"`
	}
	h.api(&list, "action", action)
	var names []string
	ids := map[string]int64{}
	for _, t := range list {
		names = append(names, t.Name)
		ids[t.Name] = t.Film + t.Series
	}
	return names, ids
}

// TestNewLists checks that a player that asks for a list that is old gets
// the new one, if the source gives it in time, and otherwise the old one,
// and that sources that its account does not use do not hold it up.
func TestNewLists(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	p := newSlowPanel(t, "Old Name")
	id, err := h.store.AddSource(ctx, source.Settings{Name: "two", Type: source.TypeXtream, URL: p.URL, Username: "viewer", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"get_vod_streams", "get_series"} {
		kind := map[string]string{"get_vod_streams": store.KindMovie, "get_series": store.KindSeries}[action]
		h.out.waits.list = 10 * time.Second
		p.set("Old Name")()
		// The first request waits for every source's first list.
		if names, _ := h.titles(action); !slices.Contains(names, "Old Name") || len(names) < 3 {
			t.Fatalf("%s: first list %v", action, names)
		}
		old := func() {
			t.Helper()
			read, err := h.store.LibraryReads(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range read {
				if r.SourceID == id && r.Kind == kind {
					titles := []store.LibraryTitle{{Key: "1", Name: "Old Name"}}
					if _, err := h.store.ApplyLibrary(ctx, id, kind, nil, titles, time.Now().Add(-library.ListTTL-time.Hour)); err != nil {
						t.Fatal(err)
					}
				}
			}
		}

		// In time: the new list.
		old()
		release := p.set("New Name")
		time.AfterFunc(100*time.Millisecond, release)
		if names, _ := h.titles(action); !slices.Contains(names, "New Name") || slices.Contains(names, "Old Name") {
			t.Errorf("%s once the new list is read in time: %v", action, names)
		}
		release()

		// Not in time: the old one, and the new one next time.
		old()
		release = p.set("Newer Name")
		h.out.waits.list = 50 * time.Millisecond
		if names, _ := h.titles(action); !slices.Contains(names, "Old Name") {
			t.Errorf("%s while the new list is read: %v", action, names)
		}

		// An account that does not use the source does not wait for it.
		h.out.waits.list = time.Minute
		if err := h.store.SetAccountSources(ctx, store.HouseholdAccount, store.Sources{Only: true, IDs: []int64{h.films(t)}}); err != nil {
			t.Fatal(err)
		}
		if names, _ := h.titles(action); len(names) < 2 || slices.Contains(names, "Old Name") {
			t.Errorf("%s of an account without the source: %v", action, names)
		}
		if err := h.store.SetAccountSources(ctx, store.HouseholdAccount, store.EverySource); err != nil {
			t.Fatal(err)
		}
		release()
		if names, _ := h.titles(action); !slices.Contains(names, "Newer Name") {
			t.Errorf("%s once the new list is read: %v", action, names)
		}
	}
}

// films returns the ID of the harness's source of films.
func (h *harness) films(t *testing.T) int64 {
	t.Helper()
	sources, err := h.store.Sources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sources {
		if s.Name == "films" {
			return s.ID
		}
	}
	t.Fatal("no source of films")
	return 0
}

// TestFirstDetails checks that a player waits longer for the details of a
// title that Overscan has none of than for those it has old ones of.
func TestFirstDetails(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	p := newSlowPanel(t, "Slow Name")
	if _, err := h.store.AddSource(ctx, source.Settings{Name: "two", Type: source.TypeXtream, URL: p.URL, Username: "viewer", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ list, info, param string }{
		{"get_vod_streams", "get_vod_info", "vod_id"}, {"get_series", "get_series_info", "series_id"},
	} {
		_, ids := h.titles(tc.list)
		id := ids["Slow Name"]
		if id == 0 {
			t.Fatalf("%s: %v", tc.list, ids)
		}
		plot := func() string {
			t.Helper()
			var info struct {
				Info struct{ Plot string } `json:"info"`
			}
			h.api(&info, "action", tc.info, tc.param, fmt.Sprint(id))
			return info.Info.Plot
		}
		h.out.waits = waits{list: 10 * time.Second, open: 10 * time.Millisecond, first: 10 * time.Second}
		release := p.set("Slow Name")
		time.AfterFunc(200*time.Millisecond, release)
		if got := plot(); !strings.Contains(got, "made-up") {
			t.Errorf("%s of a title without details: %q", tc.info, got)
		}
		release()
	}
}
