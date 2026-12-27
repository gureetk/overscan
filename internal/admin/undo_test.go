// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

var undoAction = regexp.MustCompile(`action="(/admin/undo/\d+)"`)

// undoOf returns the address that undoes what a page says was done, or "".
func undoOf(page string) string {
	if m := undoAction.FindStringSubmatch(page); m != nil {
		return m[1]
	}
	return ""
}

// A change to several channels offers to undo it, which brings the page back
// that it was made on, and says so once (D197).
func TestUndo(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	ids := ta.entryIDs()
	hx := []string{"HX-Request", "true", "HX-Current-URL", "http://example.com/admin/lineup?q=a"}
	send := func(path string, form ...string) string {
		t.Helper()
		rec := ta.do("POST", path, lineupForm(csrf, "", form...), c, hx...)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, %s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	shown := func() string {
		t.Helper()
		var out []string
		for _, name := range []string{"Alpha", "Bravo", "Charlie", "Delta"} {
			e, err := ta.st.LineupEntry(context.Background(), store.DefaultLineupID, ids[name])
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%s %s %t", e.Name, e.Group, e.Hidden))
		}
		return strings.Join(out, ", ")
	}
	was := shown()

	page := send("/admin/lineup/channels", "action", "hide", "ids", itoa(ids["Alpha"]), "ids", itoa(ids["Delta"]))
	undo := undoOf(page)
	mustContain(t, "the page after hiding", page, `<div class="did" role="status">`, "<span>Hid 2 channels.</span>", `hx-post="`+undo+`"`)
	mustNotContain(t, "the page after hiding", page, `class="alert notice"`)
	if undo == "" || shown() == was {
		t.Fatalf("nothing to undo; %s", shown())
	}
	rec := ta.do("POST", undo, lineupForm(csrf, ""), c, hx...)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/lineup?q=a" {
		t.Errorf("undo: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := shown(); got != was {
		t.Errorf("undone, the channels are %s, not %s", got, was)
	}
	page = ta.do("GET", "/admin/lineup?q=a", nil, c).Body.String()
	mustContain(t, "the page after the undo", page, "<span>Undone.</span>")
	if undoOf(page) != "" {
		t.Error("an undo offers to undo it")
	}
	mustNotContain(t, "the page after that", ta.do("GET", "/admin/lineup", nil, c).Body.String(), "Undone.", `class="did"`)

	// Once is all, and not for ever.
	ta.do("POST", undo, lineupForm(csrf, ""), c, hx...)
	mustContain(t, "undone twice", ta.do("GET", "/admin/lineup", nil, c).Body.String(), "This can no longer be undone.")
	undo = undoOf(send("/admin/lineup/channels", "action", "hide", "ids", itoa(ids["Alpha"])))
	ta.clock = ta.clock.Add(undoFor + time.Minute)
	ta.do("POST", undo, lineupForm(csrf, ""), c, hx...)
	mustContain(t, "undone too late", ta.do("GET", "/admin/lineup", nil, c).Body.String(), "This can no longer be undone.")

	// What changed since stays, and the page says so.
	undo = undoOf(send("/admin/lineup/channels", "action", "hide", "ids", itoa(ids["Bravo"]), "ids", itoa(ids["Charlie"])))
	send("/admin/lineup/channels", "action", "show", "ids", itoa(ids["Bravo"]))
	ta.do("POST", undo, lineupForm(csrf, ""), c, hx...)
	mustContain(t, "partly undone", ta.do("GET", "/admin/lineup", nil, c).Body.String(), "Undone, but for one that changed again since.")

	// The other forms that change much at once.
	groups, err := ta.st.LineupGroups(context.Background(), store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	was = shown()
	for _, tt := range [][]string{
		{fmt.Sprintf("/admin/lineup/groups/%d/hide", groups[0].ID)},
		{fmt.Sprintf("/admin/lineup/groups/%d/merge", groups[0].ID), "into", itoa(groups[1].ID)},
		{"/admin/lineup/rules", "action", "exclude"},
	} {
		undo = undoOf(send(tt[0], tt[1:]...))
		if undo == "" || shown() == was {
			t.Errorf("%s: nothing to undo; %s", tt[0], shown())
			continue
		}
		ta.do("POST", undo, lineupForm(csrf, ""), c, hx...)
		if got := shown(); got != was {
			t.Errorf("%s: undone, the channels are %s, not %s", tt[0], got, was)
		}
	}

	// What changes nothing, or cannot be done, offers nothing.
	ta.do("GET", "/admin/lineup", nil, c)
	mustNotContain(t, "nothing changed", send("/admin/lineup/channels", "action", "show", "ids", itoa(ids["Bravo"])), "/admin/undo/")
	mustNotContain(t, "a mistake", ta.do("POST", "/admin/lineup/rules", lineupForm(csrf, "", "action", "rename"), c, hx...).Body.String(), "/admin/undo/")
}

// Titles and shelves of films and series can go back too.
func TestUndoInTheLibrary(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLibrary()
	hx := []string{"HX-Request", "true", "HX-Current-URL", "http://example.com/admin/movies"}
	films := ta.titleIDs(store.KindMovie)
	state := func() string {
		t.Helper()
		shelves, err := ta.st.LibraryShelves(context.Background(), store.KindMovie)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, sh := range shelves {
			out = append(out, sh.Own)
		}
		page := ta.do("GET", "/admin/movies", nil, c).Body.String()
		return fmt.Sprint(out, strings.Count(page, "Hidden"))
	}
	was := state()
	for _, tt := range [][]string{
		{"/admin/movies/titles", "action", "hide", "ids", itoa(films["Paper Lanterns"]), "ids", itoa(films["Quiet Harbour"])},
		{fmt.Sprintf("/admin/movies/shelves/%d/down", ta.shelfIDs(store.KindMovie)["Drama"])},
	} {
		rec := ta.do("POST", tt[0], lineupForm(h[1], "", tt[1:]...), c, hx...)
		undo := undoOf(rec.Body.String())
		if undo == "" || state() == was {
			t.Errorf("%s: status %d, nothing to undo; %s", tt[0], rec.Code, state())
			continue
		}
		ta.do("POST", undo, lineupForm(h[1], ""), c, hx...)
		mustContain(t, tt[0], ta.do("GET", "/admin/movies", nil, c).Body.String(), "Undone.")
		if got := state(); got != was {
			t.Errorf("%s: undone, the library is %s, not %s", tt[0], got, was)
		}
	}
}

// Only a page of this admin is gone back to.
func TestPageBefore(t *testing.T) {
	for from, want := range map[string]string{
		"":                                "/admin/",
		"http://example.com/admin/movies": "/admin/movies",
		"http://example.com/admin/lineup?q=a%20b": "/admin/lineup?q=a%20b",
		"http://elsewhere.example/admin/movies":   "/admin/",
		"http://example.com/other":                "/admin/",
		"http://example.com//elsewhere.example/":  "/admin/",
		"::":                                      "/admin/",
	} {
		r, err := http.NewRequest("POST", "http://example.com/admin/undo/1", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("HX-Current-URL", from)
		if got := pageBefore(r); got != want {
			t.Errorf("from %q: %q, want %q", from, got, want)
		}
	}
}
