// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/store"
)

// A channel's page chooses its order and adds blocks, and each block's page
// picks what it plays and changes its settings (D163).
func TestOwnBlocksPages(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, own, ids := ta.withOwnLibrary()
	id, err := ta.st.AddOwnChannel(context.Background(), store.OwnChannel{Name: "Evening Films", Profile: "h264-720p",
		Rate: store.OwnRate24}, ta.clock)
	if err != nil {
		t.Fatal(err)
	}
	page := ownPath(id)

	if rec := ta.do("POST", page+"/order", url.Values{"csrf": {csrf}, "order": {"shuffled"}}, c); rec.Code != http.StatusSeeOther {
		t.Fatalf("order: %d %s", rec.Code, rec.Body)
	}
	if rec := ta.do("POST", page+"/order", url.Values{"csrf": {csrf}, "order": {"random"}}, c); rec.Code != http.StatusBadRequest {
		t.Errorf("an order that is none: %d", rec.Code)
	}
	body := ta.do("GET", page, nil, c).Body.String()
	for _, want := range []string{`<option value="shuffled" selected>Shuffled</option>`, "Shuffled plays everything once before any comes again.",
		"Add a time of day", "It plays the list above all day."} {
		if !strings.Contains(body, want) {
			t.Errorf("the channel's page lacks %q", want)
		}
	}

	block := func(form url.Values) *http.Response {
		t.Helper()
		form.Set("csrf", csrf)
		return ta.do("POST", page+"/block", form, c).Result()
	}
	if resp := block(url.Values{"name": {"Mornings"}, "start": {"7"}, "stop": {"09:00"}, "day": {"1"}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a time that is none: %d", resp.StatusCode)
	}
	resp := block(url.Values{"name": {"Mornings"}, "start": {"07:00"}, "stop": {"09:00"}, "day": {"1", "2", "4", "8", "16"},
		"order": {"mixed"}})
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), page+"/blocks/") {
		t.Fatalf("add: %s", resp.Status)
	}
	blockPage := resp.Header.Get("Location")
	// A block at the same time is refused, and the form keeps what was
	// typed.
	rec := ta.do("POST", page+"/block", url.Values{"csrf": {csrf}, "name": {"Breakfast"}, "start": {"08:00"}, "stop": {"10:00"},
		"day": {"1"}, "on_time": {"1"}}, c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "would play at the same time") ||
		!strings.Contains(rec.Body.String(), `value="Breakfast"`) {
		t.Errorf("a clash: %d %s", rec.Code, rec.Body)
	}

	body = ta.do("GET", page, nil, c).Body.String()
	if !strings.Contains(body, `Mornings</a><span class="note">07:00 to 09:00, Monday to Friday</span>`) || !strings.Contains(body, "0 picks") {
		t.Errorf("the channel's page does not list the block:\n%s", body)
	}
	body = ta.do("GET", blockPage+"?q=harb", nil, c).Body.String()
	for _, want := range []string{"<h1>Mornings</h1>", "07:00 to 09:00, Monday to Friday. It plays",
		"with its shows mixed", "It starts once the programme that plays at 07:00 has ended.", "Quiet Harbour (2020)",
		`action="` + blockPage + `/pick"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the block's page lacks %q", want)
		}
	}
	for _, step := range []url.Values{
		{"kind": {"film"}, "title": {strconv.FormatInt(ids["Quiet Harbour"], 10)}},
		{"kind": {"series"}, "title": {strconv.FormatInt(ids["Coastline"], 10)}},
	} {
		step.Set("csrf", csrf)
		if rec := ta.do("POST", blockPage+"/pick", step, c); rec.Code != http.StatusSeeOther {
			t.Fatalf("pick: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := ta.do("POST", blockPage+"/up", url.Values{"csrf": {csrf}, "at": {"2"}}, c); rec.Code != http.StatusSeeOther {
		t.Fatalf("up: %d %s", rec.Code, rec.Body)
	}
	ch, err := ta.st.OwnChannel(context.Background(), id)
	if err != nil || len(ch.Blocks) != 1 || len(ch.Blocks[0].Picks) != 2 || ch.Blocks[0].Picks[0].Name != "Coastline" ||
		len(ch.Picks) != 0 {
		t.Fatalf("after the picks: %+v, %v", ch, err)
	}
	if rec := ta.do("POST", blockPage+"/save", url.Values{"csrf": {csrf}, "name": {"Late"}, "start": {"23:00"}, "stop": {"01:30"},
		"day": {"32", "64"}, "on_time": {"1"}, "order": {"listed"}}, c); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	body = ta.do("GET", blockPage, nil, c).Body.String()
	if !strings.Contains(body, "23:00 to 01:30 the next day, Saturday and Sunday.") || !strings.Contains(body, "It starts on time.") {
		t.Errorf("the block's page once saved:\n%s", body)
	}
	if rec := ta.do("GET", page+"/blocks/999", nil, c); rec.Code != http.StatusNotFound {
		t.Errorf("a block that is none: %d", rec.Code)
	}
	if rec := ta.do("POST", blockPage+"/remove", url.Values{"csrf": {csrf}}, c); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != page {
		t.Errorf("remove: %d %s", rec.Code, rec.Body)
	}
	if ch, _ := ta.st.OwnChannel(context.Background(), id); len(ch.Blocks) != 0 {
		t.Errorf("the block stayed: %+v", ch.Blocks)
	}
	if own.changed < 6 {
		t.Errorf("told of %d changes", own.changed)
	}
}

func TestOwnBlocksAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, _, ids := ta.withOwnLibrary()
	h := []string{"X-CSRF-Token", csrf}
	rec := ta.apiDo("POST", "own-channels", `{"name": "Evening Films", "profile": "h264-720p", "order": "mixed"}`, c, h...)
	if rec.Code != http.StatusCreated {
		t.Fatalf("make: %d %s", rec.Code, rec.Body)
	}
	var made apiOwnChannel
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil || made.Order != "mixed" || made.Blocks == nil {
		t.Fatalf("made %+v, %v", made, err)
	}
	path := fmt.Sprintf("own-channels/%d", made.ID)

	apiErrorOf(t, ta.apiDo("POST", path+"/blocks", `{"name": "Mornings", "days": ["moon"], "start": "07:00", "stop": "09:00"}`, c, h...),
		http.StatusBadRequest, "bad_block")
	apiErrorOf(t, ta.apiDo("POST", path+"/blocks", `{"name": "Mornings", "days": ["mon"], "start": "7am", "stop": "09:00"}`, c, h...),
		http.StatusBadRequest, "bad_block")
	apiErrorOf(t, ta.apiDo("POST", path+"/blocks", `{"name": "Mornings", "start": "07:00", "stop": "09:00"}`, c, h...),
		http.StatusBadRequest, "bad_channel")
	apiErrorOf(t, ta.apiDo("POST", "own-channels/999/blocks", `{"name": "Mornings", "days": ["mon"], "start": "07:00", "stop": "09:00"}`, c, h...),
		http.StatusNotFound, "no_such_channel")
	rec = ta.apiDo("POST", path+"/blocks", fmt.Sprintf(`{"name": "Mornings", "days": ["mon", "tue"], "start": "07:00", "stop": "09:00",
		"on_time": true, "order": "shuffled", "picks": [{"kind": "film", "title": %d}]}`, ids["Quiet Harbour"]), c, h...)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	var b apiOwnBlock
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.Name != "Mornings" || strings.Join(b.Days, ",") != "mon,tue" ||
		b.Start != "07:00" || b.Stop != "09:00" || !b.OnTime || b.Order != "shuffled" || len(b.Picks) != 1 {
		t.Fatalf("added %+v, %v", b, err)
	}
	bpath := fmt.Sprintf("%s/blocks/%d", path, b.ID)
	apiErrorOf(t, ta.apiDo("POST", path+"/blocks", `{"name": "Breakfast", "days": ["mon"], "start": "08:00", "stop": "10:00"}`, c, h...),
		http.StatusBadRequest, "bad_channel")
	apiErrorOf(t, ta.apiDo("PUT", bpath+"/picks", fmt.Sprintf(`[{"kind": "film", "title": %d}]`, ids["Provider Harbour"]), c, h...),
		http.StatusBadRequest, "bad_channel")
	rec = ta.apiDo("PUT", bpath+"/picks", fmt.Sprintf(`[{"kind": "series", "title": %d}]`, ids["Coastline"]), c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name": "Coastline"`) {
		t.Errorf("picks: %d %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", bpath, `{"stop": "01:00", "start": "22:00", "days": ["sat"]}`, c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stop": "01:00"`) ||
		!strings.Contains(rec.Body.String(), `"name": "Mornings"`) || !strings.Contains(rec.Body.String(), `"name": "Coastline"`) {
		t.Errorf("change: %d %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("GET", path, "", c)
	if !strings.Contains(rec.Body.String(), `"blocks": [`) || !strings.Contains(rec.Body.String(), `"days": [`) {
		t.Errorf("the channel: %s", rec.Body)
	}
	rec = ta.apiDo("PATCH", path, `{"order": "listed"}`, c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"order": "listed"`) {
		t.Errorf("the channel's order: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("GET", path+"/blocks/999", "", c), http.StatusNotFound, "no_such_block")
	apiErrorOf(t, ta.apiDo("DELETE", path+"/blocks/999", "", c, h...), http.StatusNotFound, "no_such_block")
	if rec := ta.apiDo("DELETE", bpath, "", c, h...); rec.Code != http.StatusNoContent {
		t.Errorf("remove: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("GET", bpath, "", c), http.StatusNotFound, "no_such_block")
}
