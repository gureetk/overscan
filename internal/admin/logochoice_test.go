// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/store"
)

// withPack adds a pack of made-up pictures, whose content is no picture
// unless it is that of a picture that draws one.
func (ta *testAdmin) withPack(dir, name string, files ...string) int64 {
	ta.t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
		ta.t.Fatal(err)
	}
	at := filepath.Join(name, "pack.zip")
	if err := os.WriteFile(filepath.Join(dir, at), packZIP(ta.t, files...), 0o600); err != nil {
		ta.t.Fatal(err)
	}
	p, err := logopack.Open(filepath.Join(dir, at))
	if err != nil {
		ta.t.Fatal(err)
	}
	defer p.Close()
	id, err := ta.st.AddLogoPack(context.Background(), name, store.LogoPackFile{File: name + "/pack.zip", Pictures: len(p.Pictures),
		Countries: logopack.Places(p.Pictures)}, time.Now())
	if err != nil {
		ta.t.Fatal(err)
	}
	ta.matchPacks(context.Background())
	return id
}

// mustNotContain fails the test if a page has any of the texts.
func mustNotContain(t *testing.T, name, body string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(body, text) {
			t.Errorf("%s has %q", name, text)
		}
	}
}

// choiceOf returns the value of the button that uses the picture at a path,
// as a page offers it.
func choiceOf(t *testing.T, body, path string) string {
	t.Helper()
	m := regexp.MustCompile(`name="choice" value="(pack:\d+/[0-9a-f]{8}/` + regexp.QuoteMeta(path) + `)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the page does not offer %s:\n%s", path, body)
	}
	return m[1]
}

// TestLogoChannelsPage checks the list of channels without a logo, and a
// logo chosen for one from its close names, and taken back (D185).
func TestLogoChannelsPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	hx := []string{"HX-Request", "true"}

	body := ta.do("GET", "/admin/logos/channels", nil, c).Body.String()
	mustContain(t, "without a pack", body, "<h1>Find channels their logo</h1>", "No logo packs", `No logo <span class="count quiet">4</span>`, `href="/admin/logos/new"`)
	pack := ta.withPack(dir, "Made up", "uk/alpha-one-uk.png", "ca/alpha-ca.png", "bravo.png", "zulu.png")
	body = ta.do("GET", "/admin/logos/channels", nil, c).Body.String()
	mustContain(t, "with a pack", body, `No logo <span class="count quiet">3</span>`, `By name <span class="count quiet">1</span>`, "Use alpha-ca", "Made up, Canada",
		"/admin/logos/picture?logo=pack%3A"+strconv.FormatInt(pack, 10)+"%2F")
	mustNotContain(t, "with a pack", body, "in every lineup", "Use zulu")
	mustContain(t, "found by name alone", ta.do("GET", "/admin/logos/channels?show=by_name", nil, c).Body.String(), "Bravo", "Made up: bravo.png")

	// A close name, from the list.
	id := ta.entryID(c, "Alpha")
	target := "/admin/logos/channels/" + strconv.FormatInt(id, 10)
	canada := choiceOf(t, strings.ReplaceAll(body, "  ", " "), "ca/alpha-ca.png")
	form := url.Values{"csrf": {csrf}, "list": {"show=without"}, "every": {"1"}, "choice": {canada}}
	rec := ta.do("POST", target, form, c, hx...)
	mustContain(t, "chosen", rec.Body.String(), "Alpha shows alpha-ca.png from Made up.", `No logo <span class="count quiet">2</span>`, `By hand <span class="count quiet">1</span>`)
	if got := rec.Header().Get("HX-Replace-Url"); got != "/admin/logos/channels?show=without" {
		t.Errorf("the page's address %q", got)
	}
	if got := ta.logoOf(c, "Alpha"); got != canada {
		t.Errorf("Alpha shows %q", got)
	}
	mustContain(t, "set by hand", ta.do("GET", "/admin/logos/channels?show=by_hand", nil, c).Body.String(), "Alpha", "Made up: ca/alpha-ca.png", ">Undo</button>")
	mustContain(t, "the Logos page", ta.do("GET", "/admin/logos", nil, c).Body.String(), `<th scope="row">A pack</th>
      <td class="take">1</td>`, `<th scope="row">Chosen by hand</th>
      <td class="take">1</td>`, `<th scope="row">Nothing</th>
      <td class="take">2<span class="note">They show their names.</span></td>`)
	mustContain(t, "the pack's page", ta.do("GET", logoPackPath(pack), nil, c).Body.String(), "2 channels show a logo from it now")

	// Without htmx, the browser goes back to the list.
	form = url.Values{"csrf": {csrf}, "list": {"show=by_hand"}, "choice": {"auto"}}
	if rec := ta.do("POST", target, form, c); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/logos/channels?show=by_hand" {
		t.Errorf("undone: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := ta.logoOf(c, "Alpha"); got != "" {
		t.Errorf("Alpha shows %q after an undo", got)
	}
}

// TestLogoChoicePage checks the page where a channel's logo is chosen
// (D185): its search, its choices, and what it refuses.
func TestLogoChoicePage(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	ta.withPack(dir, "Made up", "uk/alpha-one-uk.png", "ca/alpha-ca.png", "zulu.png")
	hx := []string{"HX-Request", "true"}
	id := ta.entryID(c, "Alpha")
	target := "/admin/logos/channels/" + strconv.FormatInt(id, 10)
	back := "/admin/lineup?edit=" + strconv.FormatInt(id, 10)
	mustContain(t, "the panel", ta.do("GET", "/admin/lineup/channels/"+strconv.FormatInt(id, 10)+"/edit", nil, c, hx...).Body.String(),
		target+"?back=", "Choose from a pack")

	body := ta.do("GET", target+"?back="+url.QueryEscape(back), nil, c).Body.String()
	mustContain(t, "the page", body, "<h1>The logo of Alpha</h1>", "alpha-ca", "Made up, Canada: ca/alpha-ca.png", "Back to Channels", "No logo</button>")
	mustNotContain(t, "the page", body, "in every playlist", "Find it by itself")

	body = ta.do("GET", target+"?find=ZULU", nil, c, "HX-Request", "true", "HX-Target", "logos-found").Body.String()
	zulu := choiceOf(t, body, "zulu.png")
	mustNotContain(t, "a search's part", body, "<h1>")
	mustContain(t, "nothing found", ta.do("GET", target+"?find=yankee", nil, c).Body.String(), "No logo in your packs has “yankee”")

	post := func(target string, form url.Values) (int, string) {
		t.Helper()
		form.Set("csrf", csrf)
		rec := ta.do("POST", target, form, c, hx...)
		return rec.Code, rec.Body.String()
	}
	code, body := post(target, url.Values{"choice": {zulu}, "back": {back}, "find": {"zulu"}})
	if code != http.StatusOK || ta.logoOf(c, "Alpha") != zulu {
		t.Errorf("zulu chosen: status %d, %q", code, ta.logoOf(c, "Alpha"))
	}
	mustContain(t, "zulu chosen", body, "Alpha shows zulu.png from Made up.", "Chosen by hand from the logo pack Made up: zulu.png.", "In use", "Find it by itself", "Back to Channels")
	mustContain(t, "the panel with it", ta.do("GET", "/admin/lineup/channels/"+strconv.FormatInt(id, 10)+"/edit", nil, c, hx...).Body.String(),
		`value="pack" checked`, "Chosen by hand from the logo pack Made up: zulu.png.")
	// The panel's form keeps it.
	ta.do("POST", "/admin/lineup/channels/"+strconv.FormatInt(id, 10), lineupForm(csrf, "", "name", "Alpha Two", "visibility", "group", "logo_choice", "pack"), c, hx...)
	if got := ta.logoOf(c, "Alpha"); got != zulu {
		t.Errorf("the panel's form left %q", got)
	}

	for name, choice := range map[string]string{"nothing": "", "an address": "http://logos.example/a.png", "no pack": "pack:99/00000001/zulu.png",
		"another picture": strings.Replace(zulu, "zulu", "yankee", 1)} {
		if code, _ := post(target, url.Values{"choice": {choice}}); code != http.StatusBadRequest || ta.logoOf(c, "Alpha") != zulu {
			t.Errorf("%s: status %d", name, code)
		}
	}
	if code, body := post(target, url.Values{"choice": {"none"}}); code != http.StatusOK || !strings.Contains(body, "shows its name, without a logo.") || ta.logoOf(c, "Alpha") != "" {
		t.Errorf("none: status %d", code)
	}
	for _, gone := range []string{"/admin/logos/channels/9999", "/admin/logos/channels/x", "/admin/logos/own/9999", "/admin/logos/own/x"} {
		if rec := ta.do("GET", gone, nil, c); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d", gone, rec.Code)
		}
	}

	// In every lineup that has the channel.
	other, err := ta.st.CopyLineup(context.Background(), store.DefaultLineupID, "Other")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the Logos page of two lineups", ta.do("GET", "/admin/logos", nil, c).Body.String(), "The numbers count the channels of all your playlists together.")
	mustContain(t, "with two lineups", ta.do("GET", target+"?every=1", nil, c).Body.String(), `name="every" value="1" checked`, "the playlist Default")
	if _, body := post(target, url.Values{"choice": {"auto"}, "every": {"1"}}); !strings.Contains(body, "finds its logo by itself again, in 2 playlists.") {
		t.Errorf("auto: %s", body)
	}
	bravo := "/admin/logos/channels/" + strconv.FormatInt(ta.entryID(c, "Bravo"), 10)
	if _, body := post(bravo, url.Values{"choice": {zulu}, "every": {"1"}}); !strings.Contains(body, "Bravo shows zulu.png from Made up, in 2 playlists.") {
		t.Errorf("in every lineup: %s", body)
	}
	es, _, err := ta.st.LineupEntries(context.Background(), other, store.EntryQuery{Text: "Bravo"})
	if err != nil || len(es) != 1 || es[0].Logo != zulu {
		t.Errorf("the other lineup's: %+v, %v", es, err)
	}

	// Pictures: only a pack's, and only one that can be drawn.
	for _, bad := range []string{zulu, "http://logos.example/a.png", "", "pack:99/00000001/a.png"} {
		if rec := ta.do("GET", packPictureURL(bad), nil, c); rec.Code != http.StatusNotFound {
			t.Errorf("the picture %q: status %d", bad, rec.Code)
		}
	}
	if rec := ta.do("GET", packPictureURL(zulu), nil, nil); rec.Code == http.StatusOK {
		t.Error("a picture without a session")
	}
}

// TestOwnChannelLogo checks a pack's logo for a channel of the household's
// own (D185).
func TestOwnChannelLogo(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	pack := ta.withPack(dir, "Made up", "mine-tv.png", "zulu.png")
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	id, err := ta.st.AddOwnChannel(ctx, store.OwnChannel{Name: "Mine", Profile: "h264-720p", Rate: store.OwnRate25}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	page, target := ownPath(id), ownLogoURL(id)
	mustContain(t, "its page", ta.do("GET", page, nil, c).Body.String(), target+"?back="+url.QueryEscape(page), "Choose from a pack")
	mustContain(t, "on the list", ta.do("GET", "/admin/logos/channels", nil, c).Body.String(), `href="`+target+"?back=")
	body := ta.do("GET", target+"?back="+url.QueryEscape(page), nil, c).Body.String()
	mustContain(t, "the page", body, "The logo of Mine", "A channel of your own.", "Back to the channel", "None: devices show its name.")
	choice := choiceOf(t, body, "mine-tv.png")
	body = ta.do("POST", target, url.Values{"csrf": {csrf}, "choice": {choice}}, c, hx...).Body.String()
	mustContain(t, "chosen", body, "Mine shows mine-tv.png from Made up.", "Chosen by hand from Made up: mine-tv.png.")
	if got := ta.logoOf(c, "Mine"); got != choice {
		t.Errorf("it shows %q", got)
	}
	if rec := ta.do("POST", target, url.Values{"csrf": {csrf}, "choice": {"auto"}}, c, hx...); rec.Code != http.StatusBadRequest {
		t.Errorf("found by itself: status %d", rec.Code)
	}

	// Its own form keeps the logo, unless an address takes its place.
	mustContain(t, "its page with it", ta.do("GET", page, nil, c).Body.String(), `name="keep_logo"`, "Chosen by hand from Made up: mine-tv.png.", "An address here takes its place")
	save := func(form url.Values) string {
		t.Helper()
		for k, v := range map[string]string{"csrf": csrf, "name": "Mine", "profile": "h264-720p", "frame_rate": store.OwnRate25} {
			form.Set(k, v)
		}
		ta.do("POST", page+"/save", form, c, hx...)
		o, err := ta.st.OwnChannel(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return o.Logo
	}
	if got := save(url.Values{"keep_logo": {"1"}, "logo": {""}}); got != choice {
		t.Errorf("saved, it has %q", got)
	}
	if got := save(url.Values{"keep_logo": {"1"}, "logo": {"http://logos.example/a.png"}}); got != "http://logos.example/a.png" {
		t.Errorf("with an address, it has %q", got)
	}
	if got := save(url.Values{"keep_logo": {"1"}, "logo": {""}}); got != "" {
		t.Errorf("with the address gone, it has %q", got)
	}

	// Through the API, and gone with its pack.
	h := []string{csrfHeader, csrf}
	api := "own-channels/" + strconv.FormatInt(id, 10)
	if rec := ta.apiDo("PATCH", api, `{"logo": "pack:99/00000001/a.png"}`, c, h...); rec.Code != http.StatusBadRequest {
		t.Errorf("a logo that no pack has: status %d", rec.Code)
	}
	if rec := ta.apiDo("PATCH", api, `{"logo": "`+choice+`"}`, c, h...); rec.Code != http.StatusOK || ta.logoOf(c, "Mine") != choice {
		t.Errorf("through the API: status %d\n%s", rec.Code, rec.Body)
	}
	if rec := ta.apiDo("DELETE", "logo-packs/"+strconv.FormatInt(pack, 10), "", c, h...); rec.Code != http.StatusNoContent || ta.logoOf(c, "Mine") != "" {
		t.Errorf("without its pack: status %d, %q", rec.Code, ta.logoOf(c, "Mine"))
	}
}

// TestPackLogosAPI checks the API's lists of logos and of channels (D185),
// and the lineup files that name a pack's logo.
func TestPackLogosAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	h := []string{csrfHeader, csrf}
	pack := ta.withPack(dir, "Made up", "uk/alpha-one-uk.png", "ca/alpha-ca.png", "zulu.png")
	get := func(path string, into any) {
		t.Helper()
		rec := ta.apiDo("GET", path, "", c)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d\n%s", path, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	var found struct {
		Logos []apiPackLogo
		More  bool
	}
	get("logo-packs/logos?find=alpha&country=CA", &found)
	if len(found.Logos) != 2 || found.More || found.Logos[0].Picture != "ca/alpha-ca.png" || *found.Logos[0].Country != "ca" || found.Logos[0].PackID != pack {
		t.Errorf("found %+v", found)
	}
	var list struct {
		Channels []apiChannelLogo
		Total    int
		Counts   map[string]int
	}
	get("channel-logos?show=without&find=alpha&suggest=true", &list)
	if list.Total != 1 || list.Channels[0].Lineups != 1 || list.Counts["without"] != 4 || len(list.Channels[0].Suggestions) != 2 || list.Channels[0].Logo != nil {
		t.Fatalf("the channels %+v", list)
	}
	alpha := "lineup/channels/" + strconv.FormatInt(list.Channels[0].ID, 10)
	logo := list.Channels[0].Suggestions[0].Logo
	if rec := ta.apiDo("PATCH", alpha, `{"logo": "`+logo+`"}`, c, h...); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"logo_by_hand": "`+logo+`"`) {
		t.Errorf("chosen: status %d\n%s", rec.Code, rec.Body)
	}
	if rec := ta.apiDo("PATCH", alpha, `{"logo": "pack:99/00000001/a.png"}`, c, h...); rec.Code != http.StatusBadRequest {
		t.Errorf("a logo that no pack has: status %d", rec.Code)
	}
	get("channel-logos", &list)
	if list.Total != 4 || *list.Channels[0].Pack != "Made up" || list.Channels[0].LogoByHand == nil {
		t.Errorf("every channel %+v", list)
	}
	for _, bad := range []string{"channel-logos?show=some", "logo-packs/logos", "logo-packs/logos?find=+"} {
		if rec := ta.apiDo("GET", bad, "", c); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", bad, rec.Code)
		}
	}

	// Through a lineup file: here, and where the pack lacks the picture.
	file := ta.apiDo("GET", "lineups/file", "", c).Body.String()
	if !strings.Contains(file, "version: 5\n") || !strings.Contains(file, "pack: Made up\n") || !strings.Contains(file, "picture: ca/alpha-ca.png\n") {
		t.Fatalf("the lineup file:\n%s", file)
	}
	left := func(text string) int {
		t.Helper()
		rec := ta.apiDo("POST", "lineups/file", text, c, h...)
		var out struct{ Lineups []apiLineupImport }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusCreated {
			t.Fatalf("status %d, %v\n%s", rec.Code, err, rec.Body)
		}
		return out.Lineups[0].LeftOut.Logos
	}
	if n := left(file); n != 0 {
		t.Errorf("%d logos left out", n)
	}
	if n := left(strings.ReplaceAll(file, "alpha-ca", "yankee-ca")); n != 1 {
		t.Errorf("%d logos left out where the pack lacks one", n)
	}
	if text := importNotice([]store.LineupImport{{Name: "Kids", LeftOut: store.LeftOut{Logos: 2}}}); !strings.Contains(text, "2 channels had a logo from a logo pack that this server lacks") {
		t.Errorf("the notice: %s", text)
	}
}

// TestPackReplacedPicks says how many logos chosen by hand a pack's new file
// lacks, and sets the shared logos to come last (D185).
func TestPackReplacedPicks(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	pack := ta.withPack(dir, "Made up", "ca/alpha-ca.png", "zulu.png")
	ctx := context.Background()
	for name, find := range map[string]string{"Alpha": "alpha", "Bravo": "zulu"} {
		found, _, err := ta.packs.Search(ctx, find, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := ta.st.SetEntryLogo(ctx, store.DefaultLineupID, ta.entryID(c, name), new(found[0].Address())); err != nil {
			t.Fatal(err)
		}
	}
	rec := ta.sendFileForm("/admin/logos/packs/"+strconv.FormatInt(pack, 10), packFiles.file, url.Values{"csrf": {csrf}, "name": {"Made up"}}, "new.zip",
		packZIP(t, "ca/alpha-ca.png", "yankee.png"), c)
	mustContain(t, "replaced", rec.Body.String(), "Put the newer file in: it holds 2 logos", "It lacks the logos that you chose by hand for 1 channel, which find theirs by themselves again.")
	if a, b := ta.logoOf(c, "Alpha"), ta.logoOf(c, "Bravo"); !strings.HasSuffix(a, "/ca/alpha-ca.png") || b != "" {
		t.Errorf("after it, Alpha shows %q and Bravo %q", a, b)
	}

	body := ta.do("POST", "/admin/logos/source", url.Values{"csrf": {csrf}, "placeholders": {"1"}}, c, "HX-Request", "true").Body.String()
	mustContain(t, "shared logos last", body, `<option value="1" selected>Use another if there is one</option>`, "No provider of yours gives 10 channels the same logo now.")
	if on, err := ta.st.LogoPlaceholders(ctx); err != nil || !on {
		t.Errorf("shared logos last: %v, %v", on, err)
	}
	h := []string{csrfHeader, csrf}
	if rec := ta.apiDo("PATCH", "settings", `{"logo_placeholders": false}`, c, h...); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"logo_placeholders": false`) {
		t.Errorf("through the API: status %d\n%s", rec.Code, rec.Body)
	}
}
