// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/store"
)

// Beside a rule's form, the page shows what the rule would do as it is
// filled in, and saves nothing (D196).
func TestRulePreview(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	preview := func(path string, form ...string) string {
		t.Helper()
		rec := ta.do("POST", path, lineupForm(csrf, "", form...), c, hx...)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %q: status %d, %s", path, form, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}

	mustContain(t, "the page", ta.do("GET", "/admin/lineup/rules", nil, c).Body.String(), `<form method="post" id="new-form"`, `id="new-preview"`,
		`hx-post="/admin/lineup/rules/preview"`, "The channels that it fits show here as you fill it in")

	page := preview("/admin/lineup/rules/preview", "group", "news")
	mustContain(t, "no action yet", page, "It fits 2 channels", "Choose what to do with them.", `<strong>Alpha</strong><div class="note">in News</div>`)
	mustNotContain(t, "a part of the page", page, "<h1>", "<html")
	page = preview("/admin/lineup/rules/preview", "group", "news", "action", "regroup")
	mustContain(t, "half an action", page, "It fits 2 channels", "Name the category to move the channels to.")
	mustContain(t, "a pattern that cannot be read", preview("/admin/lineup/rules/preview", "name", "/(/", "action", "exclude"),
		"The name pattern is not a regular expression")
	mustContain(t, "nothing", preview("/admin/lineup/rules/preview", "name", "Zulu", "action", "exclude"), "It fits no channel now")

	mustContain(t, "hide", preview("/admin/lineup/rules/preview", "group", "news", "action", "exclude"),
		"It would change all 2 channels that it fits", "Nothing changes until you add it.", `<strong>Alpha</strong><div class="note">is hidden</div>`)
	mustContain(t, "number", preview("/admin/lineup/rules/preview", "name", "delta", "action", "renumber", "from", "1"),
		"It would change the one channel that it fits", `<strong>Delta</strong><div class="note">goes from number 4 to 1</div>`,
		"One other channel would change too", `<strong>Alpha</strong><div class="note">goes from number 1 to 4</div>`)

	// What was set by hand wins, and the preview says so.
	ids := ta.entryIDs()
	if rec := ta.apiDo("PATCH", fmt.Sprintf("lineup/channels/%d", ids["Alpha"]), `{"name": "Alpha One"}`, c, "X-CSRF-Token", csrf); rec.Code >= 300 {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	mustContain(t, "rename", preview("/admin/lineup/rules/preview", "group", "news", "action", "rename", "rename", "replace", "replace", "l"),
		"It would change 1 of the 2 channels that it fits", `<strong>Charlie</strong><div class="note">becomes Charie</div>`,
		`<li class="stays"><strong>Alpha One</strong><div class="note">keeps the name that you gave it</div>`)

	if list := ta.rulesOf(c, ""); len(list) != 0 {
		t.Errorf("previews saved the rules %+v", list)
	}

	// A rule that is there, and the page without the script.
	ta.do("POST", "/admin/lineup/rules", lineupForm(csrf, "", "action", "exclude", "group", "news"), c, hx...)
	id := ta.rulesOf(c, "")[0].ID
	path := fmt.Sprintf("/admin/lineup/rules/%d/preview", id)
	mustContain(t, "the rule's form", ta.do("GET", "/admin/lineup/rules", nil, c).Body.String(), fmt.Sprintf(`id="r%d-preview"`, id), `hx-post="`+path+`"`,
		fmt.Sprintf(`from:#r%d-form, toggle once from:closest details`, id))
	mustContain(t, "the rule as it is", preview(path, "action", "exclude", "group", "news"), "Saving it would change none of the 2 channels that it fits")
	mustContain(t, "the rule changed", preview(path, "action", "exclude", "group", "sports"), "Saving it would change all 2 channels that it fits",
		"Nothing changes until you save it.", "Two other channels would change too", `<strong>Alpha One</strong><div class="note">shows</div>`)
	mustContain(t, "the rule turned off", preview(path, "action", "exclude", "group", "sports", "off", "1"), "It fits 2 channels", "It is off")
	page = ta.do("POST", path, lineupForm(csrf, "", "action", "exclude", "group", "sports"), c).Body.String()
	mustContain(t, "without the script", page, "<h1>Rules for Default</h1>", `<details class="rule-edit" open>`, "Saving it would change all 2 channels that it fits")
	if got := ta.do("POST", "/admin/lineup/rules/999/preview", lineupForm(csrf, "", "action", "exclude"), c, hx...).Code; got != http.StatusNotFound {
		t.Errorf("a rule that is not there: status %d", got)
	}

	// In the API.
	var out struct {
		Matches, Changed, Others int
		Channels                 []apiRuleChange
	}
	rec := ta.apiDo("POST", "lineup/rules/preview", `{"action": "renumber", "from": 1, "match": {"name": "Delta"}}`, c, "X-CSRF-Token", csrf)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("API: status %d, %s", rec.Code, rec.Body)
	}
	if out.Matches != 1 || out.Changed != 1 || out.Others != 1 || len(out.Channels) != 2 || *out.Channels[0].Before.Number != 4 ||
		*out.Channels[0].After.Number != 1 || out.Channels[0].ID != ids["Delta"] || !out.Channels[0].Matched || out.Channels[1].Matched ||
		!out.Channels[1].Changed || out.Channels[1].After.MergedInto != nil {
		t.Errorf("API: %+v", out)
	}
	rec = ta.apiDo("POST", fmt.Sprintf("lineup/rules/%d/preview", id), `{"action": "rename"}`, c, "X-CSRF-Token", csrf)
	apiErrorOf(t, rec, http.StatusBadRequest, "bad_rule")
}

// Every change that a rule can make has its words.
func TestBecomesText(t *testing.T) {
	is := store.EntryState{Number: 7, Name: "Alpha", Group: "News"}
	with := func(change func(*store.EntryState)) store.EntryState {
		out := is
		change(&out)
		return out
	}
	for _, tt := range []struct {
		before, after store.EntryState
		want          string
	}{
		{is, with(func(e *store.EntryState) { e.Name, e.Group = "Bravo", "Sport" }), "becomes Bravo and moves from News to Sport"},
		{is, with(func(e *store.EntryState) { e.Group = "" }), "leaves News"},
		{with(func(e *store.EntryState) { e.Group = "" }), is, "moves to News"},
		{is, with(func(e *store.EntryState) { e.Hidden, e.MergedInto = true, "Alpha HD" }), "is merged into Alpha HD"},
		{with(func(e *store.EntryState) { e.Hidden, e.MergedInto = true, "Alpha HD" }), is, "shows"},
		{is, with(func(e *store.EntryState) { e.Copies = 2 }), "has 2 copies to fall back on"},
		{with(func(e *store.EntryState) { e.Copies = 2 }), is, "has no copy to fall back on"},
		{is, with(func(e *store.EntryState) { e.Number = 0 }), "loses number 7"},
		{with(func(e *store.EntryState) { e.Number = 0 }), is, "gets number 7"},
		{is, with(func(e *store.EntryState) { e.Logo = "https://logos.example/a.png" }), "gets a logo"},
		{is, with(func(e *store.EntryState) { e.Guide, e.Shift = "Bravo", -time.Hour }), "shows the guide of Bravo and shows its guide 60 minutes earlier"},
		{with(func(e *store.EntryState) { e.Guide, e.Shift = "Bravo", time.Hour }), is, "shows its own guide and shows its guide at the times it says"},
	} {
		if got := becomesText(store.RuleChange{Before: tt.before, After: tt.after}, rules.Rename); got != tt.want {
			t.Errorf("%+v to %+v: %q, want %q", tt.before, tt.after, got, tt.want)
		}
	}
	hidden := with(func(e *store.EntryState) { e.Hidden = true })
	for _, tt := range []struct {
		is     store.EntryState
		action string
		byHand bool
		want   string
	}{
		{is, "", false, "in News"},
		{store.EntryState{Name: "Alpha"}, "", false, "in no category"},
		{is, rules.Regroup, true, "stays in News, where you put it"},
		{is, rules.Regroup, false, "is in News already"},
		{hidden, rules.Exclude, false, "is hidden already"},
		{hidden, rules.Include, true, "is hidden, as you set it"},
		{is, rules.Renumber, true, "keeps number 7, which you gave it"},
		{is, rules.Guide, false, "keeps its own guide: no other channel has that name"},
		{is, rules.Merge, false, "has no copy"},
		{with(func(e *store.EntryState) { e.MergedInto = "Bravo" }), rules.Merge, false, "is merged into Bravo already"},
		{with(func(e *store.EntryState) { e.Copies = 1 }), rules.Merge, false, "has 1 copy to fall back on already"},
		{is, rules.Shift, false, "stays as it is"},
	} {
		if got := becomesText(store.RuleChange{Before: tt.is, After: tt.is, ByHand: tt.byHand}, tt.action); got != tt.want {
			t.Errorf("%s, by hand %t: %q, want %q", tt.action, tt.byHand, got, tt.want)
		}
	}
}
