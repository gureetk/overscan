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
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// fakeOwn counts what the admin tells of changes to the own channels.
type fakeOwn struct {
	st      *store.Store
	changed int
	forgot  []int64
	lists   int
}

func (f *fakeOwn) Lists(context.Context, time.Duration) { f.lists++ }

func (f *fakeOwn) Changed(context.Context) { f.changed++ }
func (f *fakeOwn) Forget(id int64)         { f.forgot = append(f.forgot, id) }
func (f *fakeOwn) Episodes(ctx context.Context, series int64) ([]store.Episode, error) {
	return f.st.Episodes(ctx, series)
}

// ownStopper records the own channels that the admin tells the hub have
// changed.
type ownStopper struct {
	fakeStreams
	changed []int64
}

func (o *ownStopper) OwnChanged(ctx context.Context, id int64) int {
	o.changed = append(o.changed, id)
	return 0
}

// withOwnLibrary gives the admin a Jellyfin server with a film and a series
// of two episodes, and an Xtream server with a film, and returns a session
// and the titles' IDs by name.
func (ta *testAdmin) withOwnLibrary() (*http.Cookie, string, *fakeOwn, map[string]int64) {
	ta.t.Helper()
	ctx := context.Background()
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	own := &fakeOwn{st: ta.st}
	ta.UseOwnChannels(own)
	den, err := ta.st.AddSource(ctx, source.Settings{Name: "den", Type: source.TypeJellyfin, URL: "http://jellyfin.example:8096",
		Password: "0123456789abcdef"})
	if err != nil {
		ta.t.Fatal(err)
	}
	main, err := ta.st.AddSource(ctx, source.Settings{Name: "main", Type: source.TypeXtream, URL: "http://provider.example",
		Username: "u", Password: "p"})
	if err != nil {
		ta.t.Fatal(err)
	}
	for _, l := range []struct {
		src   int64
		kind  string
		key   string
		shelf string
		title store.LibraryTitle
	}{
		{den, store.KindMovie, "lib1", "Films", store.LibraryTitle{Key: "f1", Category: "lib1", Name: "Quiet Harbour", Year: 2020}},
		{den, store.KindSeries, "lib2", "Shows", store.LibraryTitle{Key: "s1", Category: "lib2", Name: "Coastline"}},
		{main, store.KindMovie, "9", "Cinema", store.LibraryTitle{Key: "900", Category: "9", Name: "Provider Harbour"}},
	} {
		if _, err := ta.st.ApplyLibrary(ctx, l.src, l.kind, []store.LibraryCategory{{Key: l.key, Name: l.shelf}},
			[]store.LibraryTitle{l.title}, ta.clock); err != nil {
			ta.t.Fatal(err)
		}
	}
	ids := map[string]int64{}
	rows, err := ta.st.OwnTitleChoices(ctx, "", 100)
	if err != nil {
		ta.t.Fatal(err)
	}
	for _, r := range rows {
		ids[r.Name] = r.ID
	}
	all, _, err := ta.st.TitlePage(ctx, store.KindMovie, 0, "Provider", "", 0, 10, true, store.EverySource)
	if err != nil || len(all) != 1 {
		ta.t.Fatalf("the provider's film: %v, %v", all, err)
	}
	ids["Provider Harbour"] = all[0].ID
	if err := ta.st.SetSeriesDetails(ctx, ids["Coastline"], store.TitleDetails{}, []store.LibraryEpisode{
		{Key: "e1", Season: 1, Number: 1, Name: "Pilot", Duration: 1320},
		{Key: "e2", Season: 1, Number: 2, Name: "Fog", Duration: 1380},
	}, ta.clock); err != nil {
		ta.t.Fatal(err)
	}
	return c, csrf, own, ids
}

func TestOwnChannelsAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, own, ids := ta.withOwnLibrary()
	h := []string{"X-CSRF-Token", csrf}
	hub := &ownStopper{}
	ta.UseStreams(hub)

	// A provider's film cannot be picked, and the channel is not made.
	rec := ta.apiDo("POST", "own-channels", fmt.Sprintf(`{"name": "Evening", "profile": "h264-720p",
		"picks": [{"kind": "film", "title": %d}]}`, ids["Provider Harbour"]), c, h...)
	apiErrorOf(t, rec, http.StatusBadRequest, "bad_channel")
	rec = ta.apiDo("POST", "own-channels", `{"name": "Evening", "profile": "source"}`, c, h...)
	apiErrorOf(t, rec, http.StatusBadRequest, "bad_channel")
	if list, _ := ta.st.OwnChannels(context.Background()); len(list) != 0 {
		t.Fatalf("refused channels were made: %+v", list)
	}
	rec = ta.apiDo("POST", "own-channels", `{"name": "Evening", "profile": "h264-720p"}`, c)
	apiErrorOf(t, rec, http.StatusForbidden, "csrf")

	rec = ta.apiDo("POST", "own-channels", fmt.Sprintf(`{"name": "Evening Films", "profile": "h264-720p", "number": 701,
		"picks": [{"kind": "film", "title": %d}, {"kind": "season", "title": %d, "season": 1}]}`, ids["Quiet Harbour"], ids["Coastline"]), c, h...)
	if rec.Code != http.StatusCreated {
		t.Fatalf("make: %d %s", rec.Code, rec.Body)
	}
	var made apiOwnChannel
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	if made.Name != "Evening Films" || made.Number != 701 || made.FrameRate != "23.976" || made.ChannelID == 0 ||
		len(made.Picks) != 2 || made.Picks[0].Name != "Quiet Harbour" || made.Picks[1].Name != "Coastline, season 1" ||
		made.Picks[1].Season == nil || *made.Picks[1].Season != 1 || made.Picks[0].Source != "den" {
		t.Errorf("made %+v", made)
	}
	if own.changed == 0 {
		t.Error("the admin did not tell of the change")
	}
	path := "own-channels/" + strconv.FormatInt(made.ID, 10)

	// The profile that it plays with counts it among its uses.
	var profile apiTranscodeProfile
	rec = ta.apiDo("GET", "transcode-profiles/h264-720p", "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &profile); err != nil || profile.Uses.OwnChannels != 1 ||
		!strings.Contains(rec.Body.String(), `"own_channels": 1`) {
		t.Errorf("the profile's uses: %d %s, %v", rec.Code, rec.Body, err)
	}
	var profiles struct{ Profiles []apiTranscodeProfile }
	rec = ta.apiDo("GET", "transcode-profiles", "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &profiles); err != nil {
		t.Fatalf("the profiles: %d %s, %v", rec.Code, rec.Body, err)
	}
	var listed bool
	for _, p := range profiles.Profiles {
		if p.Name == "h264-720p" {
			listed = true
			if p.Uses.OwnChannels != 1 {
				t.Errorf("the list's uses of the profile: %+v", p.Uses)
			}
		}
	}
	if !listed {
		t.Errorf("the profile is not in the list: %s", rec.Body)
	}

	rec = ta.apiDo("GET", "own-channels", "", c)
	var list []apiOwnChannel
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Picks != nil {
		t.Errorf("list %d %s, %v", rec.Code, rec.Body, err)
	}

	rec = ta.apiDo("GET", "own-channels/choices?q=harb&series="+strconv.FormatInt(ids["Coastline"], 10), "", c)
	var choices struct {
		Shelves  []apiOwnChoice
		Titles   []apiOwnChoice
		Episodes []struct{ ID int64 }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &choices); err != nil || len(choices.Shelves) != 2 || len(choices.Titles) != 1 ||
		choices.Titles[0].Name != "Quiet Harbour" || len(choices.Episodes) != 2 {
		t.Errorf("choices %d %s, %v", rec.Code, rec.Body, err)
	}
	rec = ta.apiDo("GET", "own-channels/choices?series="+strconv.FormatInt(ids["Provider Harbour"], 10), "", c)
	apiErrorOf(t, rec, http.StatusNotFound, "no_such_series")

	rec = ta.apiDo("PATCH", path, `{"frame_rate": "25", "logo": "https://logos.example/evening.png"}`, c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"frame_rate": "25"`) ||
		!strings.Contains(rec.Body.String(), `"name": "Evening Films"`) {
		t.Errorf("change: %d %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", path, `{"logo": "file:///etc/passwd"}`, c, h...)
	apiErrorOf(t, rec, http.StatusBadRequest, "bad_channel")

	// A change whose picks or order are refused is checked first and saves
	// none of it: not the name, and nothing is told of it.
	hub.changed = nil
	told := own.changed
	for _, bad := range []string{
		`"picks": [{"kind": "season", "title": 1}]`,
		`"picks": [{"kind": "film", "title": 999999}]`,
		fmt.Sprintf(`"picks": [{"kind": "film", "title": %d}]`, ids["Provider Harbour"]),
		`"order": "backwards"`,
	} {
		rec = ta.apiDo("PATCH", path, `{"name": "Late Films", `+bad+`}`, c, h...)
		apiErrorOf(t, rec, http.StatusBadRequest, "bad_channel")
	}
	if got, err := ta.st.OwnChannel(context.Background(), made.ID); err != nil || got.Name != "Evening Films" {
		t.Errorf("after a refused change: %+v, %v", got, err)
	}
	if len(hub.changed) != 0 || own.changed != told {
		t.Errorf("a refused change was told: hub %v, playout %d, was %d", hub.changed, own.changed, told)
	}
	// A change that is allowed saves the name, the picks and the order.
	rec = ta.apiDo("PATCH", path, fmt.Sprintf(`{"name": "Late Films", "order": "shuffled", "picks": [{"kind": "series", "title": %d}]}`,
		ids["Coastline"]), c, h...)
	if got, err := ta.st.OwnChannel(context.Background(), made.ID); rec.Code != http.StatusOK || err != nil || got.Name != "Late Films" ||
		got.Order != "shuffled" || len(got.Picks) != 1 || got.Picks[0].Kind != store.PickSeries {
		t.Errorf("a change of the name, the order and the picks: %d %s, %+v, %v", rec.Code, rec.Body, got, err)
	}
	if rec = ta.apiDo("PATCH", path, `{"name": "Evening Films", "order": "listed"}`, c, h...); rec.Code != http.StatusOK {
		t.Errorf("a change back: %d %s", rec.Code, rec.Body)
	}

	hub.changed = nil
	rec = ta.apiDo("PUT", path+"/picks", fmt.Sprintf(`[{"kind": "series", "title": %d}]`, ids["Coastline"]), c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name": "Coastline"`) {
		t.Errorf("picks: %d %s", rec.Code, rec.Body)
	}
	// The hub hears of it, and ends the screens that may no longer play it.
	if len(hub.changed) != 1 || hub.changed[0] != made.ID {
		t.Errorf("the hub heard of changes to %v, want %d", hub.changed, made.ID)
	}
	rec = ta.apiDo("PUT", path+"/picks", `[{"kind": "season", "title": 1}]`, c, h...)
	apiErrorOf(t, rec, http.StatusBadRequest, "bad_channel")

	hub.changed = nil
	rec = ta.apiDo("DELETE", path, "", c, h...)
	if rec.Code != http.StatusNoContent || len(own.forgot) != 1 || own.forgot[0] != made.ID {
		t.Errorf("remove: %d %s, forgot %v", rec.Code, rec.Body, own.forgot)
	}
	if len(hub.changed) != 1 || hub.changed[0] != made.ID {
		t.Errorf("the hub heard of the removal of %v, want %d", hub.changed, made.ID)
	}
	apiErrorOf(t, ta.apiDo("GET", path, "", c), http.StatusNotFound, "no_such_channel")
	apiErrorOf(t, ta.apiDo("DELETE", path, "", c, h...), http.StatusNotFound, "no_such_channel")
}

func TestOwnChannelsPages(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, own, ids := ta.withOwnLibrary()

	rec := ta.do("GET", "/admin/channels", nil, c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Make the channel") ||
		!strings.Contains(rec.Body.String(), "this server converts nothing now") {
		t.Fatalf("the list: %d %s", rec.Code, rec.Body)
	}
	rec = ta.do("POST", "/admin/channels", url.Values{"csrf": {csrf}, "name": {" "}, "profile": {"h264-720p"}}, c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "A channel&#39;s name is 1 to 80 characters.") {
		t.Errorf("a blank name: %d %s", rec.Code, rec.Body)
	}
	rec = ta.do("POST", "/admin/channels", url.Values{"csrf": {csrf}, "name": {"Evening Films"}, "profile": {"h264-720p"},
		"frame_rate": {"25"}, "number": {"701"}}, c)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/admin/channels/") {
		t.Fatalf("make: %d %s", rec.Code, rec.Body)
	}
	page := rec.Header().Get("Location")
	id, _ := strconv.ParseInt(strings.TrimPrefix(page, "/admin/channels/"), 10, 64)

	rec = ta.do("GET", page+"?q=harb&series="+strconv.FormatInt(ids["Coastline"], 10), nil, c)
	body := rec.Body.String()
	for _, want := range []string{"Evening Films", "Quiet Harbour (2020)", "Season 1", "S1 E2, Fog", "Films", "Shows", "Nothing is on: pick what it plays below."} {
		if !strings.Contains(body, want) {
			t.Errorf("the channel's page lacks %q", want)
		}
	}
	if strings.Contains(body, "Provider Harbour") || strings.Contains(body, "Cinema") {
		t.Error("the page offers a provider's film or shelf")
	}

	pick := func(form url.Values) {
		t.Helper()
		form.Set("csrf", csrf)
		if rec := ta.do("POST", page+"/pick", form, c); rec.Code != http.StatusSeeOther {
			t.Fatalf("pick %v: %d %s", form, rec.Code, rec.Body)
		}
	}
	pick(url.Values{"kind": {"film"}, "title": {strconv.FormatInt(ids["Quiet Harbour"], 10)}})
	pick(url.Values{"kind": {"season"}, "title": {strconv.FormatInt(ids["Coastline"], 10)}, "season": {"1"}, "q": {"harb"}})
	if rec := ta.do("POST", page+"/pick", url.Values{"csrf": {csrf}, "kind": {"film"},
		"title": {strconv.FormatInt(ids["Provider Harbour"], 10)}}, c); rec.Code != http.StatusBadRequest {
		t.Errorf("a provider's film: %d", rec.Code)
	}
	names := func() []string {
		t.Helper()
		ch, err := ta.st.OwnChannel(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range ch.Picks {
			out = append(out, p.Name)
		}
		return out
	}
	if got := strings.Join(names(), "; "); got != "Quiet Harbour; Coastline, season 1" {
		t.Errorf("picks %q", got)
	}
	for _, step := range []struct{ action, at, want string }{
		{"up", "2", "Coastline, season 1; Quiet Harbour"},
		{"down", "1", "Quiet Harbour; Coastline, season 1"},
		{"unpick", "1", "Coastline, season 1"},
	} {
		if rec := ta.do("POST", page+"/"+step.action, url.Values{"csrf": {csrf}, "at": {step.at}}, c); rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", step.action, rec.Code, rec.Body)
		}
		if got := strings.Join(names(), "; "); got != step.want {
			t.Errorf("after %s: %q, want %q", step.action, got, step.want)
		}
	}
	if rec := ta.do("POST", page+"/save", url.Values{"csrf": {csrf}, "name": {"Late Films"}, "profile": {"h264-1080p"},
		"frame_rate": {"29.97"}}, c); rec.Code != http.StatusSeeOther {
		t.Errorf("save: %d %s", rec.Code, rec.Body)
	}
	if ch, _ := ta.st.OwnChannel(context.Background(), id); ch.Name != "Late Films" || ch.Profile != "h264-1080p" ||
		ch.Rate != "29.97" || ch.Number != 0 {
		t.Errorf("saved %+v", ch)
	}
	rec = ta.do("GET", "/admin/channels", nil, c)
	if !strings.Contains(rec.Body.String(), "Late Films") || !strings.Contains(rec.Body.String(), "<td>1 pick</td>") {
		t.Errorf("the list after the changes:\n%s", rec.Body)
	}
	if rec := ta.do("POST", page+"/remove", url.Values{"csrf": {csrf}}, c); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/admin/channels" {
		t.Errorf("remove: %d %s", rec.Code, rec.Body)
	}
	if rec := ta.do("GET", page, nil, c); rec.Code != http.StatusNotFound {
		t.Errorf("the removed channel's page: %d", rec.Code)
	}
	if own.lists == 0 {
		t.Error("the picker did not read the library sources' lists")
	}
	if own.changed < 6 || len(own.forgot) != 1 {
		t.Errorf("told of %d changes and forgot %v", own.changed, own.forgot)
	}
}

// An account with only some sources is offered the built-in source once
// there is an own channel, so that it can be let watch the household's own
// channels (D114).
func TestOwnSourceOnAccountPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, _, _ := ta.withOwnLibrary()
	ctx := context.Background()
	sam, err := ta.st.AddAccount(ctx, "Sam")
	if err != nil {
		t.Fatal(err)
	}
	page := fmt.Sprintf("/admin/accounts/%d", sam.ID)
	if rec := ta.do("GET", page, nil, c); strings.Contains(rec.Body.String(), `<span class="muted">Own channels</span>`) {
		t.Error("the account page offers the built-in source before there is one")
	}
	if _, err := ta.st.AddOwnChannel(ctx, store.OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: store.OwnRate25}, time.Now()); err != nil {
		t.Fatal(err)
	}
	own, name, ok, err := ta.st.OwnSourceNamed(ctx)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	rec := ta.do("GET", page, nil, c)
	if want := fmt.Sprintf(`<input type="checkbox" name="source" value="%d" checked> %s <span class="muted">Own channels</span>`, own, name); !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("the account page lacks %s", want)
	}
	rec = ta.do("POST", page+"/sources", url.Values{"csrf": {csrf}, "source": {fmt.Sprint(own)}}, c, "HX-Request", "true")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Sam gets "+name+" now.") {
		t.Errorf("the built-in source alone: %d %s", rec.Code, rec.Body)
	}
	if got := ta.accountsByName()["Sam"].Sources; !got.Only || len(got.IDs) != 1 || got.IDs[0] != own {
		t.Errorf("Sam's sources %+v", got)
	}
}
