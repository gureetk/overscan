// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/store"
)

// fakeStreams stands in for the hub.
type fakeStreams []hub.Stream

func (f fakeStreams) Streams() []hub.Stream { return f }
func (f fakeStreams) CanRepair() bool       { return true }
func (f fakeStreams) Connections() map[int64]int {
	out := map[int64]int{}
	for _, s := range f {
		out[s.SourceID]++
	}
	return out
}
func (f fakeStreams) CanConvert() bool                              { return true }
func (f fakeStreams) Encoder() hub.Encoder                          { return hub.Encoder{H264: true, ToneMap: true} }
func (f fakeStreams) StopPlayers(func(hub.Player) bool, string) int { return 0 }
func (f fakeStreams) StopSources(int64, store.Sources, string) int  { return 0 }
func (f fakeStreams) StopCut(int64, string) int                     { return 0 }
func (f fakeStreams) StopDevice(int64, string) int                  { return 0 }
func (f fakeStreams) OwnChanged(context.Context, int64) int         { return 0 }
func (f fakeStreams) StopStream(id, _ string) bool {
	for _, s := range f {
		if s.ID == id {
			return true
		}
	}
	return false
}

// withActivity gives the test admin the lineup of withLineup, a device that
// plays a channel, one that waits, and a captured request.
func (ta *testAdmin) withActivity() (*http.Cookie, string) {
	ta.t.Helper()
	ctx := context.Background()
	c, h := ta.withLineup()
	d, err := ta.st.ApproveDevice(ctx, "00:1A:79:00:00:01", 1, "Living room")
	if err != nil {
		ta.t.Fatal(err)
	}
	if _, err := ta.st.SeeDevice(ctx, "00:1A:79:00:00:02", "MAG322", ta.clock); err != nil {
		ta.t.Fatal(err)
	}
	if _, err := ta.st.CaptureRequest(ctx, store.Capture{Module: "itv", Action: "set_fav", Params: "fav_ch,type",
		Example: "type=itv&action=set_fav&fav_ch=1&token=[redacted]", UserAgent: "MAG322", DeviceID: d.ID}, ta.clock, 100); err != nil {
		ta.t.Fatal(err)
	}
	src := ta.sourceID("main")
	ta.UseStreams(fakeStreams{
		{Kind: hub.PlaysChannel, DeviceID: d.ID, EntryID: 1, SourceID: src, Source: "main", Channel: "Alpha",
			Started: ta.clock.Add(-3 * time.Minute), Bytes: 3 << 20, Playing: true, Repaired: true},
		{Kind: hub.PlaysChannel, DeviceID: 999, EntryID: 2, SourceID: src, Source: "main", Channel: "Bravo",
			Started: ta.clock.Add(-time.Minute), HLS: true},
	})
	return c, h[1]
}

func TestStreamsAPIFilms(t *testing.T) {
	ta := newTestAdmin(t)
	c, _ := ta.withActivity()
	src := ta.sourceID("main")
	// Item IDs are not lineup entries, even where the numbers are the same.
	ta.UseStreams(fakeStreams{
		{Kind: hub.PlaysMovie, DeviceID: 999, ItemID: 1, SourceID: src, Source: "main", Channel: "The Long Field",
			Started: ta.clock.Add(-time.Hour), Playing: true, Converted: true},
		{Kind: hub.PlaysEpisode, DeviceID: 999, ItemID: 2, SourceID: src, Source: "main", Channel: "Coastline S1 E2",
			Started: ta.clock.Add(-time.Minute), Transcoded: true, TranscodedBy: hub.TranscodedBySource},
		// This server's ffmpeg transcodes it (D73).
		{Kind: hub.PlaysMovie, DeviceID: 999, ItemID: 3, SourceID: src, Source: "main", Channel: "Night Train",
			Started: ta.clock.Add(-2 * time.Minute), Playing: true, Converted: true, Transcoded: true,
			TranscodedBy: hub.TranscodedByOverscan},
	})
	rec := ta.apiDo("GET", "streams", "", c)
	var streams struct{ Streams []apiStream }
	if err := json.Unmarshal(rec.Body.Bytes(), &streams); err != nil || len(streams.Streams) != 3 {
		t.Fatalf("streams: status %d, %s", rec.Code, rec.Body)
	}
	if s := streams.Streams[0]; s.Kind != "movie" || s.ItemID != 1 || s.EntryID != 0 || s.Channel != "The Long Field" ||
		!s.Converted || s.Repaired || s.TranscodedBy != "" {
		t.Errorf("stream %+v", s)
	}
	if s := streams.Streams[1]; s.Converted || !s.Transcoded || s.TranscodedBy != "source" {
		t.Errorf("stream %+v", s)
	}
	if s := streams.Streams[2]; !s.Converted || !s.Transcoded || s.TranscodedBy != "overscan" {
		t.Errorf("stream %+v", s)
	}
	if !strings.Contains(rec.Body.String(), `"transcoded_by": "overscan"`) || strings.Count(rec.Body.String(), "transcoded_by") != 2 {
		t.Errorf("streams: %s", rec.Body)
	}
}

func TestCaptureLogPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf := ta.withActivity()
	body := ta.do("GET", "/admin/capture", nil, c).Body.String()
	mustContain(t, "the capture log", body, `<a href="/admin/settings/help" aria-current="page">Help</a>`, "<h1>Requests Overscan did not understand</h1>",
		"<code>itv</code> · <code>set_fav</code>", "<code>fav_ch</code>, <code>type</code>",
		"type=itv&amp;action=set_fav&amp;fav_ch=1&amp;token=[redacted]", "Living room", "Clear the list")

	if rec := ta.do("POST", "/admin/capture/clear", url.Values{"csrf": {"wrong"}}, c); rec.Code != http.StatusForbidden {
		t.Errorf("without the token: status %d", rec.Code)
	}
	rec := ta.do("POST", "/admin/capture/clear", url.Values{"csrf": {csrf}}, c, "HX-Request", "true")
	mustContain(t, "after clearing", rec.Body.String(), "Cleared the list of 1 kind of request.", "Nothing yet")
	if rec = ta.do("POST", "/admin/capture/clear", url.Values{"csrf": {csrf}}, c); rec.Code != http.StatusSeeOther {
		t.Errorf("without htmx: status %d", rec.Code)
	}
}

func TestStreamsAndCaptureAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf := ta.withActivity()

	rec := ta.apiDo("GET", "streams", "", c)
	var streams struct{ Streams []apiStream }
	if err := json.Unmarshal(rec.Body.Bytes(), &streams); err != nil || len(streams.Streams) != 2 {
		t.Fatalf("streams: status %d, %s", rec.Code, rec.Body)
	}
	if s := streams.Streams[0]; s.Channel != "Alpha" || s.Device != "Living room" || s.Bytes != 3<<20 || !s.Playing ||
		!s.StartedAt.Equal(ta.clock.Add(-3*time.Minute)) {
		t.Errorf("stream %+v", s)
	}

	rec = ta.apiDo("GET", "capture", "", c)
	var captures struct{ Requests []apiCapture }
	if err := json.Unmarshal(rec.Body.Bytes(), &captures); err != nil || len(captures.Requests) != 1 {
		t.Fatalf("capture: status %d, %s", rec.Code, rec.Body)
	}
	if r := captures.Requests[0]; r.Action != "set_fav" || strings.Join(r.Params, ",") != "fav_ch,type" || r.Count != 1 || r.DeviceID == nil {
		t.Errorf("request %+v", r)
	}
	apiErrorOf(t, ta.apiDo("DELETE", "capture", "", c), http.StatusForbidden, "csrf")
	if rec = ta.apiDo("DELETE", "capture", "", c, csrfHeader, csrf); rec.Code != http.StatusNoContent {
		t.Errorf("clear: status %d, %s", rec.Code, rec.Body)
	}
	if rec = ta.apiDo("GET", "capture", "", c); !strings.Contains(rec.Body.String(), `"requests": []`) {
		t.Errorf("after clearing: %s", rec.Body)
	}
}
