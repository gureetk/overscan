// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// The side of the Channels pages counts what TVs show, and what there is to
// sort out; each list opens from there (D188).
func TestChannelsSide(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	chs, _ := ta.channels(c, "")
	ctx := context.Background()
	if err := ta.st.SetEntriesVisibility(ctx, store.DefaultLineupID, []int64{chs["Delta"].ID}, store.Hidden); err != nil {
		t.Fatal(err)
	}
	if err := ta.st.NoteStreamFailed(ctx, chs["Bravo"].ChannelID, ta.clock.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	page := ta.do("GET", "/admin/lineup", nil, c).Body.String()
	mustContain(t, "the side", page, "Household sees this one.", `<a href="/admin/lineup" aria-current="page">All channels<span class="aside">3</span></a>`,
		`<a href="/admin/lineup?show=failing">Not starting<span class="aside bad">1</span></a>`, `<a href="/admin/lineup?show=no_guide">No guide<span class="aside">3</span></a>`,
		`<a href="/admin/lineup?show=no_logo">No logo<span class="aside">3</span></a>`, `<a href="/admin/lineup?show=hidden">Hidden<span class="aside">1</span></a>`,
		`<a href="/admin/lineup?show=hidden">1 hidden</a> is not listed here.`, "1–3 of 3")
	mustNotContain(t, "every channel", page, ">Delta</a>")
	// A search finds hidden channels too, and numbers.
	mustContain(t, "a search", ta.do("GET", "/admin/lineup?q=delt", nil, c).Body.String(), ">Delta</a>", "Hidden</span>")
	mustContain(t, "a number", ta.do("GET", "/admin/lineup?q=2", nil, c).Body.String(), ">Bravo</a>", "1–1 of 1")

	page = ta.do("GET", "/admin/lineup?show=hidden", nil, c).Body.String()
	mustContain(t, "the hidden ones", page, `<h1 id="channels-title">Hidden channels</h1>`, ">Delta</a>", "1–1 of 1")
	page = ta.do("GET", fmt.Sprintf("/admin/lineup/channels/%d/edit", chs["Delta"].ID), nil, c, "HX-Request", "true").Body.String()
	mustContain(t, "Delta's panel", page, `name="action" value="group" class="quiet">Show the channel<`)
	if rec := ta.do("GET", "/admin/lineup?show=odd", nil, c); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "1–3 of 3") {
		t.Errorf("a list that is not: status %d", rec.Code)
	}

	// Nothing to sort out is not listed; a list that is open is, empty or
	// not.
	if _, err := ta.st.NoteStreamPlayed(ctx, chs["Bravo"].ChannelID, ta.clock); err != nil {
		t.Fatal(err)
	}
	mustNotContain(t, "the side", ta.do("GET", "/admin/lineup", nil, c).Body.String(), "Not starting")
	mustContain(t, "none that fail", ta.do("GET", "/admin/lineup?show=failing", nil, c).Body.String(),
		`aria-current="page">Not starting<`, "Every channel played the last time that someone watched it.")
	if rec := ta.apiDo("PATCH", fmt.Sprintf("lineup/channels/%d", chs["Alpha"].ID), `{"locked": true}`, c, h...); rec.Code != http.StatusOK {
		t.Fatalf("lock Alpha: %d", rec.Code)
	}
	mustContain(t, "a lock", ta.do("GET", "/admin/lineup", nil, c).Body.String(), `<span title="It needs the PIN to play.">Locked</span>`)
}

// The panel of a category's settings saves them all at once (D188).
func TestCategorySettings(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	news := ta.groups(c)["News"]
	path := fmt.Sprintf("/admin/lineup/groups/%d/settings", news.ID)
	back := fmt.Sprintf("group=%d", news.ID)

	rec := ta.do("POST", path, lineupForm(csrf, back, "name", " Headlines ", "from", "200", "transcode", "never", "locked", "1"), c, hx...)
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Replace-Url") != "/admin/lineup?"+back {
		t.Errorf("save: status %d, HX-Replace-Url %q", rec.Code, rec.Header().Get("HX-Replace-Url"))
	}
	mustContain(t, "the page saved", rec.Body.String(), "Saved Headlines.", `<h1 id="channels-title">Headlines</h1>`, "This category is hidden from TVs, with its channels.")
	g := ta.groups(c)["Headlines"]
	if g.ID != news.ID || !g.Hidden || !g.Locked || g.NumbersFrom == nil || *g.NumbersFrom != 200 || g.Transcode.Mode != "never" {
		t.Errorf("saved: %+v", g)
	}
	form := lineupForm(csrf, back, "name", "Headlines", "from", "200", "transcode", "never", "locked", "1")
	mustContain(t, "the same again", ta.do("POST", path, form, c, hx...).Body.String(), "Nothing to change.")
	// Shown again, with nothing of its own.
	ta.do("POST", path, lineupForm(csrf, back, "name", "News", "from", "", "transcode", "as_needed", "shown", "1"), c, hx...)
	if g := ta.groups(c)["News"]; g.ID != news.ID || g.Hidden || g.Locked || g.NumbersFrom != nil {
		t.Errorf("given back: %+v", g)
	}

	// A mistake leaves the panel open, and changes nothing.
	for _, tc := range []struct {
		form   url.Values
		status int
		text   string
	}{
		{lineupForm(csrf, back, "name", " ", "transcode", "as_needed", "shown", "1"), http.StatusBadRequest, "name"},
		{lineupForm(csrf, back, "name", "Sports", "transcode", "as_needed", "shown", "1"), http.StatusConflict, "Another category has that name"},
		{lineupForm(csrf, back, "name", "News", "from", "0", "transcode", "as_needed", "shown", "1"), http.StatusBadRequest, "from 1 to 999999"},
		{lineupForm(csrf, back, "name", "News", "transcode", "odd", "shown", "1"), http.StatusBadRequest, ""},
	} {
		rec := ta.do("POST", path, tc.form, c, hx...)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.text) || !strings.Contains(rec.Body.String(), "Settings of News") {
			t.Errorf("%v: status %d, want %d with %q and the panel", tc.form, rec.Code, tc.status, tc.text)
		}
	}
	if g := ta.groups(c)["News"]; g.ID != news.ID || g.Hidden {
		t.Errorf("after the mistakes: %+v", g)
	}
	if rec := ta.do("POST", "/admin/lineup/groups/999/settings", form, c, hx...); rec.Code != http.StatusNotFound {
		t.Errorf("no such category: status %d", rec.Code)
	}
}

// The channels that do not start, hidden until they play again and shown
// again all at once, or one by one, from their list (D134, D188).
func TestFailingList(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	chs, _ := ta.channels(c, "")
	for _, name := range []string{"Alpha", "Bravo"} {
		if err := ta.st.NoteStreamFailed(ctx, chs[name].ChannelID, ta.clock.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	held := func() string {
		t.Helper()
		now, _ := ta.channels(c, "")
		var out []string
		for _, name := range []string{"Alpha", "Bravo", "Charlie"} {
			if now[name].Health.HiddenUntilPlayed {
				out = append(out, name)
			}
		}
		return strings.Join(out, ", ")
	}
	page := ta.do("GET", "/admin/lineup?show=failing", nil, c).Body.String()
	mustContain(t, "the list", page, "Hide all 2 until they play again", "never opens a channel to test it")
	mustNotContain(t, "the list", page, "hidden again")

	rec := ta.do("POST", "/admin/lineup/failing", lineupForm(csrf, "show=failing", "held", "1"), c, hx...)
	mustContain(t, "after hiding all", rec.Body.String(), "Hid 2 channels until they play again.", "Show the 2 hidden again")
	if got := held(); got != "Alpha, Bravo" {
		t.Errorf("hidden: %q", got)
	}
	// One of them, which stays on the list.
	rec = ta.do("POST", fmt.Sprintf("/admin/lineup/channels/%d/health", chs["Alpha"].ID), lineupForm(csrf, "show=failing", "from", "list", "held", "0"), c, hx...)
	mustContain(t, "after showing one", rec.Body.String(), "Showed Alpha again.", "Hide it until it plays again", "Show the hidden again", `<div id="channel-panel"></div>`)
	if got := held(); got != "Bravo" {
		t.Errorf("hidden after one: %q", got)
	}
	// A category's alone.
	back := url.Values{"show": {"failing"}, "group": {fmt.Sprint(ta.groups(c)["News"].ID)}}.Encode()
	ta.do("POST", "/admin/lineup/failing", lineupForm(csrf, back, "held", "1"), c, hx...)
	if got := held(); got != "Alpha, Bravo" {
		t.Errorf("hidden after a category's: %q", got)
	}
	rec = ta.do("POST", "/admin/lineup/failing", lineupForm(csrf, "show=failing", "held", "0"), c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/lineup?show=failing" || held() != "" {
		t.Errorf("shown again without htmx: %d, %q, %q", rec.Code, rec.Header().Get("Location"), held())
	}
}

// The channels without a guide come with what their names come close to,
// used one by one or all those left ticked (D188).
func TestGuideMatches(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, f, chans, ids := ta.withChoices()
	ctx := context.Background()
	hx := []string{"HX-Request", "true"}
	charlie, delta := entryOf(t, ta, c, "Charlie"), entryOf(t, ta, c, "Delta")

	page := ta.do("GET", "/admin/lineup?show=no_guide", nil, c).Body.String()
	pick := fmt.Sprintf("%d=guide:%d", charlie, ids["other.example"])
	mustContain(t, "one match", page, `<h1 id="channels-title">Channels with no guide</h1>`, "<strong>Other</strong>", "extra, by its name",
		"Its programmes, once Overscan has read them", `name="pick" value="`+pick+`"`, "Nothing close enough",
		fmt.Sprintf(`href="/admin/guides/channels/%d?back=%%2Fadmin%%2Flineup%%3Fshow%%3Dno_guide"`, chans["Delta"]))
	mustNotContain(t, "one match", page, "Use the ticked matches", ">Alpha</a>", ">Bravo</a>")

	f.suggest[chans["Delta"]] = f.options[1:]
	page = ta.do("GET", "/admin/lineup?show=no_guide", nil, c).Body.String()
	other := fmt.Sprintf("%d=channel:%d", delta, chans["Alpha"])
	mustContain(t, "two matches", page, "Use the ticked matches", `type="checkbox" name="pick" value="`+pick+`" checked form="use-matches"`,
		`type="checkbox" name="pick" value="`+other+`" checked form="use-matches"`, "main&#39;s own guide, by its name", "Now: Alpha Morning")
	rec := ta.do("POST", "/admin/lineup/matches", lineupForm(csrf, "show=no_guide", "pick", pick, "pick", other), c, hx...)
	mustContain(t, "both used", rec.Body.String(), "Used 2 matches.", "Every channel that TVs show has a guide.")
	if g, _ := ta.st.ChannelGuideOf(ctx, chans["Charlie"]); !g.Chosen || g.GuideChannelID != ids["other.example"] {
		t.Errorf("Charlie's guide %+v", g)
	}
	if g, _ := ta.st.ChannelGuideOf(ctx, chans["Delta"]); !g.Chosen || g.UseChannel != chans["Alpha"] {
		t.Errorf("Delta's guide %+v", g)
	}

	for _, tc := range []struct {
		pick   string
		status int
	}{{"", http.StatusBadRequest}, {"x=none", http.StatusBadRequest}, {fmt.Sprintf("%d=auto", delta), http.StatusBadRequest},
		{fmt.Sprintf("%d=guide:999", delta), http.StatusBadRequest}, {"999=none", http.StatusNotFound}} {
		if rec := ta.do("POST", "/admin/lineup/matches", lineupForm(csrf, "show=no_guide", "pick", tc.pick), c, hx...); rec.Code != tc.status {
			t.Errorf("the match %q: status %d, want %d", tc.pick, rec.Code, tc.status)
		}
	}
	if rec := ta.do("POST", "/admin/lineup/matches", lineupForm(csrf, "show=no_guide"), c, hx...); rec.Code != http.StatusBadRequest {
		t.Errorf("no match: status %d", rec.Code)
	}
}

// The channels without a logo come with what a pack has that is close to
// their names (D188).
func TestLogoMatches(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	hx := []string{"HX-Request", "true"}
	page := ta.do("GET", "/admin/lineup?show=no_logo", nil, c).Body.String()
	mustContain(t, "without a pack", page, "Nothing close enough", "Add a pack of logos.")
	mustNotContain(t, "without a pack", page, ">Choose</a>")

	ta.withPack(dir, "Made up", "uk/alpha-one-uk.png", "zulu.png")
	page = ta.do("GET", "/admin/lineup?show=no_logo", nil, c).Body.String()
	mustContain(t, "with a pack", page, "alpha-one-uk", "Made up", "Use it", "Add another pack of logos.")
	alpha := ta.entryID(c, "Alpha")
	_, rest, ok := strings.Cut(page, fmt.Sprintf(`name="pick" value="%d=`, alpha))
	if !ok {
		t.Fatalf("no match for Alpha: %s", page)
	}
	logo, _, _ := strings.Cut(rest, `"`)
	rec := ta.do("POST", "/admin/lineup/matches", lineupForm(csrf, "show=no_logo", "pick", fmt.Sprintf("%d=%s", alpha, logo)), c, hx...)
	mustContain(t, "the match used", rec.Body.String(), "Alpha shows alpha-one-uk.png from Made up.")
	if got := ta.logoOf(c, "Alpha"); got != logo {
		t.Errorf("Alpha's logo %q, want %q", got, logo)
	}
}

func TestShortList(t *testing.T) {
	for _, tc := range []struct {
		words []string
		want  string
	}{
		{nil, ""}, {[]string{"a"}, "a"}, {[]string{"a", "b", "c"}, "a, b and c"}, {[]string{"a", "b", "c", "d"}, "a, b and 2 more"},
	} {
		if got := shortList(tc.words, 3); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.words, got, tc.want)
		}
	}
}
