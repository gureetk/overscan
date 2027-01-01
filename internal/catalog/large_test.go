// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// largeServer lists n channels, a hundred to a category, as a playlist, as an
// Xtream server and as a Stalker portal, whose answer takes some 1,300 bytes
// a channel, as portals' answers do.
func largeServer(t *testing.T, n int) *httptest.Server {
	t.Helper()
	padding := strings.Repeat(`"another_field":"0",`, 50)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w := bufio.NewWriter(rw)
		defer w.Flush()
		list := func(n int, item func(i int)) {
			for i := range n {
				if i > 0 {
					w.WriteByte(',')
				}
				item(i)
			}
		}
		switch what := r.URL.Path + "?" + r.URL.Query().Get("action"); what {
		case "/list.m3u?":
			fmt.Fprintln(w, "#EXTM3U")
			for i := range n {
				fmt.Fprintf(w, "#EXTINF:-1 tvg-id=\"c%d.example\" group-title=\"Group %d\",Channel %d\nhttp://streams.example/%d.ts\n", i, i/100, i, i)
			}
		case "/player_api.php?":
			io.WriteString(w, `{"user_info":{"auth":1,"status":"Active","max_connections":"1","allowed_output_formats":["ts"]}}`)
		case "/player_api.php?get_live_categories":
			io.WriteString(w, "[")
			list((n+99)/100, func(i int) { fmt.Fprintf(w, `{"category_id":"%d","category_name":"Group %d"}`, i, i) })
			io.WriteString(w, "]")
		case "/player_api.php?get_live_streams":
			io.WriteString(w, "[")
			list(n, func(i int) {
				fmt.Fprintf(w, `{"name":"Channel %d","stream_type":"live","stream_id":%d,"epg_channel_id":"c%d.example","category_id":"%d"}`, i, i+1, i, i/100)
			})
			io.WriteString(w, "]")
		case "/stalker_portal/server/load.php?handshake":
			io.WriteString(w, `{"js":{"token":"0123456789ABCDEF"}}`)
		case "/stalker_portal/server/load.php?get_profile":
			io.WriteString(w, `{"js":{"id":"1"}}`)
		case "/stalker_portal/server/load.php?get_main_info":
			io.WriteString(w, `{"js":{"end_date":"2030-01-01"}}`)
		case "/stalker_portal/server/load.php?get_genres":
			io.WriteString(w, `{"js":[`)
			list((n+99)/100, func(i int) { fmt.Fprintf(w, `{"id":"%d","title":"Group %d"}`, i, i) })
			io.WriteString(w, `]}`)
		case "/stalker_portal/server/load.php?get_all_channels":
			io.WriteString(w, `{"js":{"total_items":0,"data":[`)
			list(n, func(i int) {
				fmt.Fprintf(w, `{"id":"%d","name":"Channel %d","number":"%d",%s"cmd":"ffmpeg http:\/\/localhost\/ch\/%d_","tv_genre_id":"%d","xmltv_id":"c%d.example"}`, i+1, i, i+1, padding, i+1, i/100, i)
			})
			io.WriteString(w, `]}}`)
		default:
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// largeSources are the settings that read srv as each kind of source with
// channels.
func largeSources(srv *httptest.Server) map[string]source.Settings {
	s := source.Settings{Name: "main", Refresh: time.Hour, MaxConnections: 1, Numbers: source.NumbersPlaylist}
	playlist, panel, portal := s, s, s
	playlist.Type, playlist.URL = source.TypeM3U, srv.URL+"/list.m3u"
	panel.Type, panel.URL, panel.Username, panel.Password = source.TypeXtream, srv.URL, "viewer", "password"
	portal.Type, portal.URL = source.TypeStalker, srv.URL+"/stalker_portal/c/"
	portal.Device = source.Device{MAC: "00:1A:79:00:00:01", Serial: "SN0001"}
	return map[string]source.Settings{"playlist": playlist, "xtream": panel, "portal": portal}
}

// A source of each kind with more than 50,000 channels is read whole (D205).
// The portal's answer is larger than the 64 MiB that its other answers may
// take.
func TestLargeSources(t *testing.T) {
	const n = 52_000
	for name, settings := range largeSources(largeServer(t, n)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, _ := newPortalRefresher(t)
			res, err := r.read(context.Background(), settings, 0)
			if err != nil || res.listed.Total() != n || len(res.channels) != n || res.skipped != 0 {
				t.Fatalf("%d channels listed, %d kept, %d skipped, %v", res.listed.Total(), len(res.channels), res.skipped, err)
			}
			if c := res.channels[n-1]; c.Name != fmt.Sprintf("Channel %d", n-1) || c.Category != fmt.Sprintf("Group %d", (n-1)/100) {
				t.Errorf("the last channel: %+v", c)
			}
		})
	}
}

// lineupNames are the names of the channels in the household's lineup.
func lineupNames(t *testing.T, st *store.Store) []string {
	t.Helper()
	channels, err := st.LineupChannels(context.Background(), store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range channels {
		out = append(out, c.Name)
	}
	return out
}

// A source that lists more channels than Overscan keeps brings the first of
// them, and says how many did not fit. Categories left out take no place,
// and every category can be chosen, those past the most too (D205).
func TestMoreChannelsThanKept(t *testing.T) {
	const n = 500 // in five categories of a hundred
	for name, settings := range largeSources(largeServer(t, n)) {
		t.Run(name, func(t *testing.T) {
			r, st, logs := newPortalRefresher(t)
			r.maxChannels = 150
			ctx := context.Background()
			id, err := st.AddSource(ctx, settings)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := r.Test(ctx, settings); err != nil || got.Channels != n {
				t.Errorf("a test found %d channels, %v", got.Channels, err)
			}
			changes, err := r.Refresh(ctx, settings, id)
			if err != nil || changes != (store.CatalogChanges{Added: 150, Over: 350}) {
				t.Fatalf("refresh: %+v, %v", changes, err)
			}
			if got := lineupNames(t, st); len(got) != 150 || got[0] != "Channel 0" || got[149] != "Channel 149" {
				t.Errorf("channels %q", got)
			}
			if !strings.Contains(logs.String(), "more channels than Overscan keeps") || !strings.Contains(logs.String(), "kept=150 over=350") {
				t.Errorf("the log says nothing of it:\n%s", logs.String())
			}
			if src, err := st.Source(ctx, id); err != nil || src.RefreshError != "" {
				t.Errorf("the source says %q, %v", src.RefreshError, err)
			}
			cats, _, err := st.SourceCategories(ctx, id, store.KindLive, "")
			if err != nil || len(cats) != 5 || cats[4].Name != "Group 4" || cats[4].Items != 100 {
				t.Errorf("categories %+v, %v", cats, err)
			}

			// Only the last category: it was past the most.
			if _, err := st.SetCategoryChoice(ctx, id, store.KindLive, true, false, time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := st.TickCategories(ctx, id, store.KindLive, map[string]bool{"Group 0": false, "Group 1": false, "Group 2": false, "Group 3": false}, time.Now()); err != nil {
				t.Fatal(err)
			}
			changes, err = r.Refresh(ctx, settings, id)
			if err != nil || changes != (store.CatalogChanges{Added: 100, Missing: 150, LeftOut: 400}) {
				t.Errorf("with one category: %+v, %v", changes, err)
			}
			if got := lineupNames(t, st); len(got) != 100 || got[0] != "Channel 400" {
				t.Errorf("channels with one category: %q", got)
			}

			// None: the source is still read, and brings nothing.
			if _, err := st.TickCategories(ctx, id, store.KindLive, map[string]bool{"Group 4": false}, time.Now()); err != nil {
				t.Fatal(err)
			}
			if changes, err = r.Refresh(ctx, settings, id); err != nil || changes != (store.CatalogChanges{Missing: 100, LeftOut: 500}) {
				t.Errorf("with no category: %+v, %v", changes, err)
			}
		})
	}
}

// A playlist's channel keeps its key, and so its ID, whether or not the
// channels that share its guide ID or its name are in a category that the
// source brings (D205).
func TestKeysDoNotHangOnCategories(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.body.Store(`#EXTM3U
#EXTINF:-1 tvg-id="news.example" group-title="One",News
http://streams.example/1.ts
#EXTINF:-1 tvg-id="news.example" group-title="Two",News HD
http://streams.example/2.ts
#EXTINF:-1 group-title="two",Sport
http://streams.example/3.ts
#EXTINF:-1 group-title="Two",Sport
http://streams.example/4.ts
`)
	keys := func() map[string]string {
		t.Helper()
		if _, err := h.r.Refresh(ctx, h.source(), h.srcID); err != nil {
			t.Fatal(err)
		}
		got, err := h.store.StreamsByKey(ctx, h.srcID, xtreamKeyPrefix)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := keys()
	if len(before) != 4 || before["name:sport|two#2"] != "http://streams.example/4.ts" || before["name:news|one"] == "" {
		t.Fatalf("keys %v", before)
	}
	if _, err := h.store.SetCategoryChoice(ctx, h.srcID, store.KindLive, true, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.TickCategories(ctx, h.srcID, store.KindLive, map[string]bool{"two": false}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if after := keys(); !reflect.DeepEqual(after, before) {
		t.Errorf("keys with a category left out\n%v\nwant\n%v", after, before)
	}
}

// A source that lists channels without end is refused (D205).
func TestListingEnds(t *testing.T) {
	r, _, _ := newPortalRefresher(t)
	l, err := r.newListing(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	l.most = 1
	for range maxListed {
		if err := l.add("One", keyFields{}, func(int) store.CatalogChannel { return store.CatalogChannel{} }); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.add("One", keyFields{}, nil); err == nil || !strings.Contains(err.Error(), "more than 1000000 channels") {
		t.Errorf("past the end: %v", err)
	}
	if len(l.kept) != 1 || len(l.fields) != 1 {
		t.Errorf("kept %d channels and the names of %d", len(l.kept), len(l.fields))
	}
}

// A portal's list that breaks off changes nothing.
func TestPortalListBreaksOff(t *testing.T) {
	whole := largeServer(t, 300)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(whole.URL + r.URL.String())
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		var body io.Reader = resp.Body
		if r.URL.Query().Get("action") == "get_all_channels" {
			body = io.LimitReader(body, 100_000)
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, body)
	}))
	defer srv.Close()
	r, st, _ := newPortalRefresher(t)
	ctx := context.Background()
	settings := largeSources(whole)["portal"]
	id, err := st.AddSource(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Refresh(ctx, settings, id); err != nil {
		t.Fatal(err)
	}
	broken := largeSources(srv)["portal"]
	if changes, err := r.Refresh(ctx, broken, id); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a list that breaks off: %+v, %v", changes, err)
	}
	if got := lineupNames(t, st); len(got) != 300 {
		t.Errorf("%d channels after it", len(got))
	}
}
