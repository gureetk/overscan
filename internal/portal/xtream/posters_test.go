// SPDX-License-Identifier: AGPL-3.0-or-later

package xtream

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// TestPosters checks that a list leaves the poster of a film or a series
// empty where its source gives only a placeholder, so that a player can tell
// that there is none, and that opening one gives the poster that its details
// name, there and in the list from then on (D179).
func TestPosters(t *testing.T) {
	h := newHarness(t)
	const pictures = "http://img.example/"
	var films, series []string
	for i := 1; i <= store.SharedPicture+2; i++ {
		films = append(films, fmt.Sprintf(`{"stream_id":%d,"name":"Film %d","category_id":"1","stream_icon":"%snone.jpg"}`, i, i, pictures))
		series = append(series, fmt.Sprintf(`{"series_id":%d,"name":"Show %d","category_id":"1","cover":"%snone.jpg"}`, i, i, pictures))
	}
	films = append(films, `{"stream_id":50,"name":"Film 50","category_id":"1","stream_icon":"`+pictures+`50.jpg"}`)
	replies := map[string]string{
		"get_vod_categories": `[{"category_id":"1","category_name":"More"}]`, "get_vod_streams": "[" + strings.Join(films, ",") + "]",
		"get_series_categories": `[{"category_id":"1","category_name":"More"}]`, "get_series": "[" + strings.Join(series, ",") + "]",
		"get_vod_info 1":     `{"info":{"cover_big":"` + pictures + `1-big.jpg"}}`,
		"get_vod_info 2":     `{"info":{"cover_big":"` + pictures + `none.jpg","movie_image":"` + pictures + `2.jpg"}}`,
		"get_vod_info 3":     `{"info":{"cover_big":"` + pictures + `none.jpg","movie_image":"` + pictures + `none.jpg"}}`,
		"get_vod_info 50":    `{"info":{"cover_big":"` + pictures + `none.jpg"}}`,
		"get_series_info 1":  `{"info":{"cover_big":"` + pictures + `s1.jpg","cover":"` + pictures + `none.jpg"},"episodes":[]}`,
		"get_series_info 11": `{"info":{"cover":"` + pictures + `none.jpg"},"episodes":[]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		reply, ok := replies[strings.TrimSpace(q.Get("action")+" "+q.Get("vod_id")+q.Get("series_id"))]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	if _, err := h.store.AddSource(context.Background(), source.Settings{Name: "two", Type: source.TypeXtream, URL: srv.URL,
		Username: "viewer", Password: "pw"}); err != nil {
		t.Fatal(err)
	}

	type listed struct {
		id     int64
		poster string
	}
	list := func() map[string]listed {
		t.Helper()
		out := map[string]listed{}
		var films []filmJSON
		h.api(&films, "action", "get_vod_streams")
		for _, f := range films {
			out[f.Name] = listed{f.StreamID, f.Icon}
		}
		var series []struct {
			ID    int64  `json:"series_id"`
			Name  string `json:"name"`
			Cover string `json:"cover"`
		}
		h.api(&series, "action", "get_series")
		for _, s := range series {
			out[s.Name] = listed{s.ID, s.Cover}
		}
		return out
	}
	// The panel's lists are there at once, and the new source's once they
	// are read.
	var l map[string]listed
	for range 500 {
		if l = list(); l["Film 1"].id != 0 && l["Show 1"].id != 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	address := func(name, picture string) string {
		if picture == "" {
			return ""
		}
		return h.front.URL + artwork.TitlePath(artwork.LargePosterKind, l[name].id, pictures+picture)
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		l = list()
		for name, picture := range want {
			if got := l[name].poster; got != address(name, picture) {
				t.Errorf("%s, %s: listed with %q, want %q", when, name, got, address(name, picture))
			}
		}
	}
	check("at first", map[string]string{"Film 1": "", "Film 2": "", "Film 3": "", "Film 12": "", "Film 50": "50.jpg", "Show 1": "", "Show 11": ""})

	opened := map[string]string{"Film 1": "1-big.jpg", "Film 2": "2.jpg", "Film 3": "", "Film 50": "50.jpg", "Show 1": "s1.jpg", "Show 11": ""}
	for name, picture := range opened {
		var got string
		if strings.HasPrefix(name, "Film") {
			var info struct {
				Info struct {
					Big   string `json:"cover_big"`
					Image string `json:"movie_image"`
				} `json:"info"`
			}
			h.api(&info, "action", "get_vod_info", "vod_id", fmt.Sprint(l[name].id))
			got = info.Info.Big
			if info.Info.Image != got {
				t.Errorf("%s: cover_big %q and movie_image %q", name, got, info.Info.Image)
			}
		} else {
			var info struct {
				Info struct {
					Cover string `json:"cover"`
				} `json:"info"`
			}
			h.api(&info, "action", "get_series_info", "series_id", fmt.Sprint(l[name].id))
			got = info.Info.Cover
		}
		if got != address(name, picture) {
			t.Errorf("%s: opened with %q, want %q", name, got, address(name, picture))
		}
	}
	opened["Film 12"] = "" // not opened
	check("once opened", opened)
}
