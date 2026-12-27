// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// TestFirstSteps leads a new server from its first source to its first TV
// and a PIN, on Home, and then shows Home (D200).
func TestFirstSteps(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestServer(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	f := &fakeSources{}
	ta.UseSources(f)
	ta.UseSupport(Support{Listen: ":8080"})
	ctx := context.Background()
	hx := []string{"HX-Request", "true", "X-CSRF-Token", csrf}
	form := func(kv ...string) url.Values {
		v := url.Values{"csrf": {csrf}, "from": {"home"}}
		for i := 0; i < len(kv); i += 2 {
			v.Add(kv[i], kv[i+1])
		}
		return v
	}
	post := func(path string, status int, kv ...string) string {
		t.Helper()
		rec := ta.do("POST", path, form(kv...), c, hx...)
		if rec.Code != status {
			t.Fatalf("POST %s: %d, want %d: %s", path, rec.Code, status, rec.Body)
		}
		return rec.Body.String()
	}
	open := func(n int) string {
		return fmt.Sprintf(`aria-current="step">
    <span class="step-no" aria-hidden="true">%d</span>`, n)
	}

	page := ta.home(c)
	mustContain(t, "at first", page, `<div id="home" class="first-steps"`, "Let’s get something on the TV", open(1), `action="/admin/first/source"`, "Check it",
		"Bring back a backup", "Leave the steps")
	mustNotContain(t, "at first", page, `name="name"`, `name="bring"`, "On now, at home", "every 3s")

	// Step 1: one that cannot be read is not added, and what was typed
	// stays.
	f.testErr = &source.Error{Field: "url", Text: "The server does not answer."}
	at := "http://provider.example/main.m3u"
	page = post("/admin/first/source", http.StatusBadRequest, "type", "m3u", "url", at, "max_connections", "2")
	mustContain(t, "not read", page, "The server does not answer.", `value="`+at+`"`, open(1))
	if srcs, _ := ta.st.Sources(ctx); len(srcs) != 0 {
		t.Fatalf("one that cannot be read was added: %+v", srcs)
	}
	f.testErr = nil
	page = post("/admin/first/source", http.StatusOK, "type", "m3u", "url", at, "max_connections", "2")
	mustContain(t, "added", page, "An M3U playlist, which Overscan calls main.", "Overscan is reading what main has.", open(2), `hx-trigger="every 3s"`)
	id := ta.sourceID("main")
	src, err := ta.st.Source(ctx, id)
	if err != nil || src.MaxConnections != 2 {
		t.Errorf("the source: %+v, %v", src, err)
	}

	// Step 2: its categories, of which some are taken.
	chs := func(at ...string) []store.CatalogChannel {
		var out []store.CatalogChannel
		for i, category := range at {
			name := fmt.Sprint("Channel ", i+1)
			out = append(out, store.CatalogChannel{IdentityKey: name, Name: name, Category: category, StreamURL: "http://streams.example/" + fmt.Sprint(i)})
		}
		return out
	}
	read := func() {
		t.Helper()
		if _, err := ta.st.ApplyCatalog(ctx, id, chs("News", "News", "Sports"), ta.clock); err != nil {
			t.Fatal(err)
		}
	}
	if err := ta.st.SetRefreshResult(ctx, id, ta.clock, "the server answered 503"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a first read that failed", ta.home(c), "The last read failed: the server answered 503.", "Overscan tries again by itself.", open(2))
	if err := ta.st.SetRefreshResult(ctx, id, ta.clock, ""); err != nil {
		t.Fatal(err)
	}
	read()
	page = ta.home(c)
	mustContain(t, "to choose from", page, open(2), `<input type="checkbox" name="tick" value="News">`, "2 channels", "Take those ticked", "Take them all")
	mustNotContain(t, "to choose from", page, "every 3s", "Bring back a backup")
	source := fmt.Sprint(id)
	mustContain(t, "none ticked", post("/admin/first/take", http.StatusBadRequest, "source", source, "listed", "News", "listed", "Sports"), "Tick at least one category, or take them all.", open(2))
	post("/admin/first/take", http.StatusNotFound, "source", "99", "every", "1")
	f.readErr = errors.New("the server answered 503")
	post("/admin/first/take", http.StatusBadGateway, "source", source, "listed", "News", "listed", "Sports", "tick", "News")
	f.readErr = nil
	if len(f.refreshd) == 0 || f.refreshd[0] != id {
		t.Errorf("read again: %v", f.refreshd)
	}
	read()
	page = ta.home(c)
	mustContain(t, "taken", page, "2 of 3 channels.", open(3), "http://example.com:8080/c/", `action="/admin/devices/pair"`, `id="first-waiting"`)

	// Step 3: a box that shows its digits.
	mustContain(t, "wrong digits", post("/admin/devices/pair", http.StatusNotFound, "code", "111111", "label", "Den"), "No box is waiting with the code 111111.", `value="111111"`, `value="Den"`, open(3))
	if _, err := ta.st.RequestPairing(ctx, boxMAC, "MAG322", boxCode, store.HashSecret("box secret"), ta.clock); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "one that waits", ta.home(c), "A MAG322 is showing", "Turn away", open(3))
	page = post("/admin/devices/pair", http.StatusOK, "code", boxCode, "label", "Den")
	mustContain(t, "let in", page, "That is all a TV needs", "Den is in.", open(4), `action="/admin/settings/pin"`, "Not now, go to Home")

	// Step 4, after which Home is there for good.
	mustContain(t, "a bad PIN", post("/admin/settings/pin", http.StatusBadRequest, "pin", "12"), "A PIN has 4 to 8 digits.", open(4))
	page = post("/admin/settings/pin", http.StatusOK, "pin", "2468")
	mustContain(t, "done", page, "Set the PIN.", "On now, at home")
	mustNotContain(t, "done", page, "first-steps")
	if err := ta.setPIN(ctx, ""); err != nil {
		t.Fatal(err)
	}
	mustNotContain(t, "without the PIN again", ta.home(c), "first-steps")
}

// TestFirstStepsOtherwise takes the other ways through the first steps: a
// folder, a TV app, every category, and leaving them.
func TestFirstStepsOtherwise(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestServer(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.UseSources(&fakeSources{})
	ctx := context.Background()
	post := func(path string, kv ...string) string {
		t.Helper()
		v := url.Values{"csrf": {csrf}, "from": {"home"}}
		for i := 0; i < len(kv); i += 2 {
			v.Add(kv[i], kv[i+1])
		}
		rec := ta.do("POST", path, v, c, "HX-Request", "true", "X-CSRF-Token", csrf)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s: %d: %s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}

	// The recordings' own source is no source of TV.
	if _, err := ta.st.AddSource(ctx, source.Settings{Name: recordingSourceName, Type: source.TypeFolder, URL: "/srv/recordings"}); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "recordings alone", ta.home(c), `action="/admin/first/source"`)

	// A folder brings all that it holds.
	mustContain(t, "a folder", post("/admin/first/source", "type", "folder", "folder_path", "/srv/films"),
		"A folder on this server, which Overscan calls films.", "Every film and series of films.", `action="/admin/devices/pair"`)

	// A source added elsewhere, whose categories nobody chose, brings them
	// all; one that waits for a choice is asked about here.
	id, err := ta.addSource(ctx, source.Settings{Name: "main", URL: "http://provider.example/main.m3u"}, true)
	if err != nil {
		t.Fatal(err)
	}
	read := func() {
		t.Helper()
		if _, err := ta.st.ApplyCatalog(ctx, id, []store.CatalogChannel{{IdentityKey: "a", Name: "Alpha", Category: "News", StreamURL: "http://streams.example/a"}}, ta.clock); err != nil {
			t.Fatal(err)
		}
		if err := ta.st.SetRefreshResult(ctx, id, ta.clock, ""); err != nil {
			t.Fatal(err)
		}
	}
	read()
	mustContain(t, "another source", ta.home(c), "From films and main.", `action="/admin/first/take"`, "1 channel")
	post("/admin/first/take", "source", fmt.Sprint(id), "every", "1")
	read()
	if choice, err := ta.st.CategoryChoice(ctx, id, store.KindLive); err != nil || choice.OnlyTicked {
		t.Errorf("take them all: %+v, %v", choice, err)
	}
	mustContain(t, "both taken", ta.home(c), `action="/admin/devices/pair"`)

	// A TV app counts as a TV.
	if _, err := ta.setLogin(ctx, householdAccount, "den", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a TV app", ta.home(c), "A TV app can sign in as Household.", "Not now, go to Home")

	// Leaving them is for good.
	mustContain(t, "left", post("/admin/first/done"), "On now, at home")
	mustNotContain(t, "left", ta.home(c), "first-steps")
}
