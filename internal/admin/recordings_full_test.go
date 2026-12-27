// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// TestRecordingsFull chooses what happens when recordings take all their
// room, keeps one, and names those that went (D199).
func TestRecordingsFull(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	now := ta.now()
	rec := &fakeRecorder{dir: t.TempDir(), used: 25 << 30}
	ta.UseRecorder(rec)

	// While recording is off there is nothing to choose.
	mustNotContain(t, "off", ta.do("GET", "/admin/recordings", nil, c).Body.String(), `id="recordings-full"`)
	if err := ta.st.SetRecordingsCap(ctx, 25); err != nil {
		t.Fatal(err)
	}

	made := func(title string, ago time.Duration) store.Recording {
		t.Helper()
		start := now.Add(-ago)
		r, err := ta.st.ScheduleRecording(ctx, store.Recording{AccountID: 1, EntryID: 1, Channel: "Alpha", Title: title,
			Start: start, Stop: start.Add(time.Hour), CreatedAt: start})
		if err == nil {
			err = ta.st.SetRecordingState(ctx, r.ID, store.RecordingDone, rec.dir, title+".ts", 1<<30, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	seen, news := made("Boats", 72*time.Hour), made("The News", 48*time.Hour)
	src, err := ta.st.AddSource(ctx, source.Settings{Name: "recordings", Type: source.TypeFolder, URL: rec.dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ta.st.ApplyLibrary(ctx, src, store.KindMovie, nil, []store.LibraryTitle{{Key: "Boats.ts", Name: "Boats"}}, now); err != nil {
		t.Fatal(err)
	}
	films, _, err := ta.st.AdminTitles(ctx, store.TitleQuery{Kind: store.KindMovie, Text: "Boats"}, 0, 5)
	if err != nil || len(films) != 1 {
		t.Fatalf("films %+v, %v", films, err)
	}
	if err := ta.st.SetProgress(ctx, 1, store.Progress{TitleID: films[0].ID, Finished: true, WatchedAt: now.Add(-24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}

	// Nothing goes by itself, and the page and Home say that the room is
	// used.
	full := "The recordings take all their room"
	page := ta.do("GET", "/admin/recordings", nil, c).Body.String()
	mustContain(t, "stop", page, full+". Delete some, or give them more", `<option value="stop" selected>Stop, and tell me</option>`,
		`<div class="note">Watched</div>`)
	mustNotContain(t, "stop", page, "/keep", "Deleted to make room", "never go")
	mustContain(t, "stop", ta.home(c), full)

	// Once old ones may go, neither does, and each can be kept.
	set := func(v string) string {
		t.Helper()
		return ta.do("POST", "/admin/settings/recordings/full", lineupForm(csrf, "", "full", v), c, hx...).Body.String()
	}
	page = set("watched")
	mustContain(t, "watched", page, "the oldest recording that somebody has watched to the end goes, then the next.",
		`<option value="watched" selected>`, "Those that you keep never go.", fmt.Sprintf(`action="/admin/recordings/%d/keep"`, seen.ID))
	mustNotContain(t, "watched", page, full)
	mustNotContain(t, "watched", ta.home(c), full)
	mustContain(t, "none such", set("newest"), "Overscan stops, or deletes the oldest")

	act := func(r store.Recording, action string) string {
		t.Helper()
		return ta.do("POST", fmt.Sprintf("/admin/recordings/%d/%s", r.ID, action), lineupForm(csrf, ""), c, hx...).Body.String()
	}
	mustContain(t, "kept", act(seen, "keep"), "Boats stays until you delete it.", "Watched, and kept", "Do not keep",
		full+", and there is none that may go. Delete some")
	mustContain(t, "kept", ta.home(c), full)
	page = set("oldest")
	mustContain(t, "oldest", page, "the oldest recording goes, then the next: those that somebody has watched first.")
	mustNotContain(t, "oldest", page, full)
	mustContain(t, "free", act(seen, "free"), "Boats can go to make room.", `<div class="note">Watched</div>`)

	// The API says and sets the same.
	type answer struct {
		Keep, Watched bool
	}
	var got answer
	patch := func(id int64, body string) {
		t.Helper()
		r := ta.apiDo("PATCH", fmt.Sprintf("recordings/%d", id), body, c, h...)
		if r.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", body, r.Code, r.Body)
		}
		got = answer{}
		if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}
	if patch(seen.ID, `{"keep": true}`); got != (answer{true, true}) {
		t.Errorf("kept: %+v", got)
	}
	if patch(seen.ID, `{"keep": false}`); got != (answer{false, true}) {
		t.Errorf("not kept: %+v", got)
	}
	apiErrorOf(t, ta.apiDo("PATCH", fmt.Sprintf("recordings/%d", seen.ID), `{}`, c, h...), http.StatusBadRequest, "bad_json")
	apiErrorOf(t, ta.apiDo("PATCH", "recordings/9999", `{"keep": true}`, c, h...), http.StatusNotFound, "not_found")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"recordings_full": "newest"}`, c, h...), http.StatusBadRequest, "bad_recordings_full")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"recordings_full": 3}`, c, h...), http.StatusBadRequest, "bad_json")
	mustContain(t, "settings", ta.apiDo("PATCH", "settings", `{"recordings_full": "watched"}`, c, h...).Body.String(), `"recordings_full": "watched"`)

	// Those that went are named.
	spare, err := ta.st.SpareRecordings(ctx, rec.dir, store.RecordingsFullOldest, now)
	if err != nil || len(spare) != 2 || spare[0].ID != seen.ID || spare[1].ID != news.ID {
		t.Fatalf("spare %+v, %v", spare, err)
	}
	for i, r := range spare {
		if err := ta.st.RecordingGone(ctx, r, now.Add(time.Duration(i-3)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	page = ta.do("GET", "/admin/recordings", nil, c).Body.String()
	mustContain(t, "gone", page, "Deleted to make room", `<span class="strong">Boats</span>`, "from Alpha, watched. Deleted ",
		"from Alpha, not watched to the end. Deleted ", full+", and there is none that may go")
	if strings.Index(page, "The News") > strings.Index(page, "Boats") {
		t.Error("the last one to go is not first")
	}
	var list struct {
		Deleted []struct {
			Title   string
			Watched bool
		}
	}
	if err := json.Unmarshal(ta.apiDo("GET", "recordings", "", c, h...).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Deleted) != 2 || list.Deleted[0].Title != "The News" || list.Deleted[0].Watched || !list.Deleted[1].Watched {
		t.Errorf("deleted: %+v", list.Deleted)
	}
}
