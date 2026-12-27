// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// withBlend makes two sources that share a channel, and a lineup with a
// group that takes a category of each, and returns the lineup, the group
// and the sources' IDs.
func (ta *testAdmin) withBlend() (lineup, group, one, two int64) {
	ta.t.Helper()
	ctx := context.Background()
	add := func(name, category string, channels ...string) int64 {
		id, err := ta.st.AddSource(ctx, source.Settings{Name: name, URL: "http://provider.example/" + name + ".m3u"})
		if err != nil {
			ta.t.Fatal(err)
		}
		var chs []store.CatalogChannel
		for _, c := range channels {
			chs = append(chs, store.CatalogChannel{IdentityKey: c, Name: c, Category: category, StreamURL: "http://streams.example/" + name})
		}
		if _, err := ta.st.ApplyCatalog(ctx, id, chs, ta.clock); err != nil {
			ta.t.Fatal(err)
		}
		return id
	}
	one = add("one", "UK", "UK | Harbour News", "UK | Meadow", "UK | Lantern")
	two = add("two", "Britain", "UK: Harbour News")
	lineup, err := ta.st.NewLineup(ctx, "Ours")
	if err != nil {
		ta.t.Fatal(err)
	}
	if group, err = ta.st.CreateLineupGroup(ctx, lineup, "Granite"); err != nil {
		ta.t.Fatal(err)
	}
	if err := ta.st.SetGroupCategories(ctx, lineup, group, []store.CategoryRef{{SourceID: one, Name: "UK"}, {SourceID: two, Name: "Britain"}}); err != nil {
		ta.t.Fatal(err)
	}
	return lineup, group, one, two
}

// A group's page previews and saves what happens to its channels' names,
// and which source plays first (D186).
func TestNamesAndFailoverPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	lineup, group, one, two := ta.withBlend()
	in := fmt.Sprintf("?lineup=%d", lineup)
	path := fmt.Sprintf("/admin/lineup/groups/%d/names", group)
	back := url.Values{"lineup": {fmt.Sprint(lineup)}, "group": {fmt.Sprint(group)}}.Encode()

	page := ta.do("GET", "/admin/lineup"+in+fmt.Sprintf("&group=%d", group), nil, c).Body.String()
	mustContain(t, "the category's channels", page, `href="`+path+in+`"`)
	page = ta.do("GET", path+in, nil, c).Body.String()
	mustContain(t, "the page", page, "<h1>Granite</h1>", `<strong>UK</strong> <span class="muted">from one</span>`, `<strong>Britain</strong> <span class="muted">from two</span>`,
		`name="also" value="UK |"`, "3 names here start with", `name="short-`+fmt.Sprint(one)+`" maxlength="20" value="" placeholder="one"`, "Granite has 4 channels")
	mustNotContain(t, "the page", page, "As Ours has it", "Nothing changes until you save")

	// A preview changes nothing.
	form := []string{"remove", "UK:\r\n\r\n", "also", "UK |", "prefix", "1", "short-" + fmt.Sprint(one), "ON", "copies", "exact",
		"first_source", fmt.Sprint(two), "first_source", fmt.Sprint(two)}
	rec := ta.do("POST", path, lineupForm(csrf, back, append(form, "action", "preview")...), c, hx...)
	mustContain(t, "the preview", rec.Body.String(), `name="remove" value="UK:" checked`, `name="remove" value="UK |" checked`,
		"<strong>ON | Meadow</strong>", `<strong>two | Harbour News</strong><div class="note">UK: Harbour News on two, then one</div>`,
		"Granite will have 3 channels", "1 of them has a second source to fall back on. Nothing changes until you save.")
	if chs, _ := ta.channels(c, in); chs["UK | Meadow"].Name != "UK | Meadow" {
		t.Errorf("a preview changed the names: %+v", chs["UK | Meadow"])
	}

	// Saved, it is so.
	rec = ta.do("POST", path, lineupForm(csrf, back, form...), c, hx...)
	mustContain(t, "the page saved", rec.Body.String(), "Saved. TVs show it now", `value="ON"`, "<strong>two | Harbour News</strong>", "Granite has 3 channels")
	chs, _ := ta.channels(c, in)
	shown, copied := chs["UK: Harbour News"], chs["UK | Harbour News"]
	if shown.Name != "two | Harbour News" || shown.RuleBackups != 1 || shown.Hidden || !copied.Hidden || copied.MergedInto == nil ||
		chs["UK | Meadow"].Name != "ON | Meadow" {
		t.Errorf("the lineup holds %+v", chs)
	}
	page = ta.do("GET", "/admin/lineup"+in+fmt.Sprintf("&group=%d", group), nil, c).Body.String()
	mustContain(t, "the category's channels", page, "1–3 of 3", fmt.Sprintf(`<a href="/admin/lineup?group=%d&amp;lineup=%d&amp;show=copies">1 copy</a>`, group, lineup))
	page = ta.do("GET", "/admin/lineup"+in+fmt.Sprintf("&group=%d&show=copies", group), nil, c).Body.String()
	mustContain(t, "the category's copies", page, "1–1 of 1", "ON | Harbour News",
		`title="A copy of two | Harbour News, which plays it when its own stream does not start.">Copy</span>`)
	panel := ta.do("GET", fmt.Sprintf("/admin/lineup/groups/%d/settings%s", group, in), nil, c, hx...).Body.String()
	mustContain(t, "the category's settings", panel, "4 channels, 3 shown.",
		"Granite takes “UK:” and “UK |” out and puts the source&#39;s short name in front and shows channels with the same name once.")
	panel = ta.do("GET", fmt.Sprintf("/admin/lineup/channels/%d/edit%s", shown.ID, in), nil, c, hx...).Body.String()
	mustContain(t, "the channel's panel", panel, "ON | Harbour News on one", "Its copies play after any above:")
	mustNotContain(t, "the channel's panel", panel, "A rule ")
	page = ta.do("GET", "/admin/sources", nil, c).Body.String()
	mustContain(t, "the sources' page", page, `name="short_name" maxlength="20" size="12" value="ON" placeholder="one"`)

	// A mistake comes back with what was sent, and changes nothing.
	rec = ta.do("POST", path, lineupForm(csrf, back, "remove", "/(/", "copies", "none"), c, hx...)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a mistake: status %d", rec.Code)
	}
	mustContain(t, "a mistake's page", rec.Body.String(), "not a regular expression that Overscan reads", `name="remove" value="/(/" checked`)
	rec = ta.do("POST", path, lineupForm(csrf, back, "remove", "/(/", "copies", "none", "action", "preview"), c, hx...)
	if rec.Code != http.StatusOK {
		t.Errorf("a mistake's preview: status %d", rec.Code)
	}

	// Without htmx, saving goes back to the page.
	rec = ta.do("POST", path, lineupForm(csrf, back, form...), c)
	if to := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || to != path+in {
		t.Errorf("saved without htmx: status %d to %s", rec.Code, to)
	}
	for _, p := range []string{"/admin/lineup/groups/999/names" + in, path, "/admin/lineup/groups/x/names", "/admin/lineup/names?lineup=99"} {
		if rec := ta.do("GET", p, nil, c); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d", p, rec.Code)
		}
	}
}

// A playlist's settings set what its categories follow, and a category's page says
// so, and starts from it once the group no longer does (D186).
func TestNamesOfEveryGroup(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	lineup, group, _, two := ta.withBlend()
	in := fmt.Sprintf("?lineup=%d", lineup)
	path := fmt.Sprintf("/admin/lineup/groups/%d/names", group)
	back := url.Values{"lineup": {fmt.Sprint(lineup)}}.Encode()

	mustContain(t, "the lineup's page", ta.do("GET", "/admin/lineup"+in, nil, c).Body.String(), `href="/admin/lineup/names`+in+`"`)
	rec := ta.do("POST", "/admin/lineup/names", lineupForm(csrf, back, "remove", "UK |\nUK:", "copies", "exact", "first_source", fmt.Sprint(two)), c, hx...)
	mustContain(t, "the lineup's names", rec.Body.String(), "<h1>Settings of Ours</h1>", "Saved.", "<strong>Harbour News</strong>")
	mustNotContain(t, "the lineup's names", rec.Body.String(), "As Ours has it")
	page := ta.do("GET", path+in, nil, c).Body.String()
	mustContain(t, "the group's page", page, `<select name="follow_names"`, `<select name="follow_failover"`, `<option value="1" selected>As Ours has it</option>`,
		"Ours</a> takes “UK |” and “UK:” out.", "Ours</a> shows channels with the same name once, and plays two first.")
	mustNotContain(t, "the group's page", page, `name="remove"`, `name="first_source"`)

	settings := func() store.GroupSettings {
		t.Helper()
		groups, err := ta.st.LineupGroups(ctx, lineup)
		if err != nil || len(groups) != 1 {
			t.Fatalf("%+v, %v", groups, err)
		}
		return groups[0].Settings
	}
	// Both still followed: nothing of its own.
	ta.do("POST", path, lineupForm(csrf, back, "follow_names", "1", "follow_failover", "1"), c, hx...)
	if set := settings(); set != (store.GroupSettings{}) {
		t.Errorf("a group that follows its lineup: %+v", set)
	}
	// Names of its own, whose fields were not sent, start from the lineup's.
	rec = ta.do("POST", path, lineupForm(csrf, back, "follow_names", "", "follow_failover", "1", "action", "preview"), c, hx...)
	page = rec.Body.String()
	mustContain(t, "names of its own", page, `name="remove" value="UK |" checked`, `name="remove" value="UK:" checked`,
		`<option value="1" selected>As Ours has it</option>`, `<option value="" selected>Just for Granite</option>`)
	mustNotContain(t, "names of its own", page, `name="first_source"`)
	// Kept as the sources give them, whatever the lineup says.
	ta.do("POST", path, lineupForm(csrf, back, "remove", "", "follow_failover", "1"), c, hx...)
	if set := settings(); set.Names == nil || set.Names.Changes() || set.Failover != nil {
		t.Errorf("a group with names of its own: %+v", set)
	}
	ta.do("POST", path, lineupForm(csrf, back, "follow_names", "1", "copies", "none", "first_source", "", "prefer", ""), c, hx...)
	if set := settings(); set.Names != nil || set.Failover == nil || set.Failover.On() {
		t.Errorf("a group that does not fail over: %+v", set)
	}
	// Nothing said above, and nothing on the page: no setting.
	ta.do("POST", "/admin/lineup/names", lineupForm(csrf, back, "remove", "", "copies", "none"), c, hx...)
	ta.do("POST", path, lineupForm(csrf, back, "remove", " ", "copies", "none"), c, hx...)
	if set := settings(); set != (store.GroupSettings{}) {
		t.Errorf("a group that says nothing: %+v", set)
	}
}

// The API sets, shows and previews names and failover, and a source's
// short name (D186).
func TestNamesAndFailoverAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	lineup, group, one, two := ta.withBlend()
	in := fmt.Sprintf("?lineup=%d", lineup)
	groupPath := fmt.Sprintf("lineup/groups/%d%s", group, in)
	send := func(method, path, body string, status int, into any) string {
		t.Helper()
		rec := ta.apiDo(method, path, body, c, h...)
		if rec.Code != status {
			t.Fatalf("%s %s %s: status %d, want %d: %s", method, path, body, rec.Code, status, rec.Body)
		}
		if into != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Body.String()
	}

	var src apiSource
	send("PATCH", fmt.Sprintf("sources/%d", one), `{"short_name": " ON "}`, http.StatusOK, &src)
	if src.ShortName != "ON" {
		t.Errorf("the source: %+v", src)
	}
	if body := send("PATCH", fmt.Sprintf("sources/%d", one), `{"short_name": "`+strings.Repeat("x", 21)+`"}`, http.StatusBadRequest, nil); !strings.Contains(body, "bad_short_name") {
		t.Errorf("a long short name: %s", body)
	}

	var l apiLineup
	send("PATCH", fmt.Sprintf("lineups/%d", lineup), `{"names": {"remove": ["UK |"], "prefix": true}}`, http.StatusOK, &l)
	if l.Name != "Ours" || l.Names == nil || !l.Names.Prefix || l.Failover != nil {
		t.Errorf("the lineup: %+v", l)
	}
	var preview struct {
		Channels  []apiPreviewChannel
		Total     int
		Copies    int
		NameMarks []apiNameMark `json:"name_marks"`
	}
	send("POST", fmt.Sprintf("lineup/groups/%d/preview%s", group, in),
		fmt.Sprintf(`{"names": {"remove": ["UK:", "UK |"]}, "failover": {"copies": "exact", "sources": [%d, %d]}}`, two, one), http.StatusOK, &preview)
	if preview.Total != 3 || preview.Copies != 1 || len(preview.NameMarks) != 0 || len(preview.Channels) != 3 {
		t.Fatalf("the preview: %+v", preview)
	}
	if p := preview.Channels[2]; p.Name != "Harbour News" || p.Source != "two" || p.GroupID == nil || *p.GroupID != group || len(p.Backups) != 1 ||
		p.Backups[0].Source != "one" || p.Backups[0].ChannelName != "UK | Harbour News" {
		t.Errorf("the preview's last channel: %+v", p)
	}
	send("POST", "lineup/preview"+in, `{"names": null}`, http.StatusOK, &preview)
	if preview.Total != 4 || len(preview.NameMarks) != 1 || preview.NameMarks[0].Text != "UK |" || preview.NameMarks[0].Names != 3 {
		t.Errorf("the lineup's preview: %+v", preview)
	}

	var g apiGroup
	send("PATCH", groupPath, fmt.Sprintf(`{"failover": {"copies": "name", "sources": [%d], "prefer": "hd"}, "name": "Harbour"}`, two), http.StatusOK, &g)
	if g.Name != "Harbour" || g.Names != nil || g.Failover == nil || g.Failover.Copies != rules.ByName || g.Failover.Prefer != "HD" ||
		!slices.Equal(g.Failover.Sources, []int64{two}) || g.Backed != 0 {
		t.Errorf("the group: %+v, %+v", g, g.Failover)
	}
	send("PATCH", groupPath, `{"names": {"remove": ["UK |", "UK:"], "prefix": false}}`, http.StatusOK, &g)
	if g.Names == nil || g.Failover == nil || g.Backed != 1 {
		t.Errorf("the group with names: %+v", g)
	}
	send("PATCH", groupPath, `{"names": null, "failover": null}`, http.StatusOK, &g)
	if g.Names != nil || g.Failover != nil {
		t.Errorf("the group without either: %+v", g)
	}

	for _, m := range []struct{ method, path, body, code string }{
		{"PATCH", groupPath, `{}`, "bad_json"},
		{"PATCH", groupPath, `{"names": {"take": "x"}}`, "bad_settings"},
		{"PATCH", groupPath, `{"names": {"remove": ["/(/"]}}`, "bad_settings"},
		{"PATCH", groupPath, `{"failover": {"copies": "logo"}}`, "bad_settings"},
		{"PATCH", groupPath, `{"failover": {"copies": "name", "sources": [99]}}`, "bad_settings"},
		{"PATCH", fmt.Sprintf("lineups/%d", lineup), `{}`, "bad_json"},
		{"POST", "lineup/preview" + in, `{"failover": "none"}`, "bad_settings"},
	} {
		if body := send(m.method, m.path, m.body, http.StatusBadRequest, nil); !strings.Contains(body, m.code) {
			t.Errorf("%s %s %s: %s, want %s", m.method, m.path, m.body, body, m.code)
		}
	}
	send("PATCH", fmt.Sprintf("lineup/groups/%d", group), `{"names": null}`, http.StatusNotFound, nil) // another lineup's
	send("POST", "lineup/groups/999/preview"+in, `{}`, http.StatusNotFound, nil)
	send("PATCH", "lineups/99", `{"names": null}`, http.StatusNotFound, nil)
}
