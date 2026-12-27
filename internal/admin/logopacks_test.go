// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/store"
)

// packZIP makes a ZIP file of made-up pictures.
func packZIP(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("a picture of " + n))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// withPacks gives the test admin the channels of withLineup and what
// matches them with logo packs, and returns the packs' folder.
func (ta *testAdmin) withPacks() (*http.Cookie, string, string) {
	ta.t.Helper()
	c, h := ta.withLineup()
	root := ta.t.TempDir()
	dir := filepath.Join(root, LogoPacksFolder)
	ta.UseUploads(root)
	k := logopack.NewKeeper(ta.st, ta.log, dir)
	art := artwork.New(filepath.Join(root, "artwork"), ta.log, "test")
	art.UsePacks(func(address string) ([]byte, error) { return k.Picture(context.Background(), address) })
	ta.UseLogoPacks(k, art)
	return c, h[1], dir
}

// logoOf returns the address of the logo that a channel of withLineup
// shows, "" for none.
func (ta *testAdmin) logoOf(c *http.Cookie, name string) string {
	ta.t.Helper()
	e, err := ta.st.LineupEntry(context.Background(), store.DefaultLineupID, ta.entryID(c, name))
	if err != nil {
		ta.t.Fatal(err)
	}
	return e.Logo
}

// kept returns the names of the folders of uploads in dir.
func kept(dir string) int {
	entries, _ := os.ReadDir(dir)
	return len(entries)
}

// TestLogosPage checks the Logos page (D184): a pack uploaded, changed,
// moved, turned off and deleted, and the choice of which logos come first.
func TestLogosPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	ctx := context.Background()
	hx := []string{"HX-Request", "true"}
	send := func(target string, form url.Values, name string, data []byte) (int, string) {
		t.Helper()
		form.Set("csrf", csrf)
		rec := ta.sendFileForm(target, packFiles.file, form, name, data, c)
		return rec.Code, rec.Body.String()
	}

	body := ta.do("GET", "/admin/logos", nil, c).Body.String()
	mustContain(t, "the page without packs", body, `<a href="/admin/logos" aria-current="page">`, "<h1>Every channel's logo</h1>",
		`href="/admin/logos/new"`, `<option value="provider" selected>`, `<th scope="row">Nothing</th>
      <td class="take">4<span class="note">They show their names.</span></td>`)
	mustContain(t, "the form", ta.do("GET", "/admin/logos/new", nil, c).Body.String(), `<a href="/admin/logos/new" aria-current="page">`,
		`<option value="pack" selected>`)

	// What is no pack is refused, and not kept.
	for _, tc := range []struct {
		name string
		file string
		data []byte
		text string
	}{
		{"no file", "", nil, "Choose the pack&#39;s ZIP file."},
		{"an empty file", "a.zip", nil, "The logo pack is empty."},
		{"a RAR file", "a.rar", []byte("Rar!\x1a\x07\x01\x00"), "Overscan reads no RAR, 7z or tar files"},
		{"a 7z file named as a ZIP", "a.zip", []byte("7z\xbc\xaf\x27\x1c\x00\x04"), "Overscan reads no RAR, 7z or tar files"},
		{"a cut ZIP", "a.zip", packZIP(t, "alpha.png", "bravo.png")[:60], "This ZIP file cannot be read."},
		{"no logos", "a.zip", packZIP(t, "alpha.svg", "read me.txt"), "holds no logos that Overscan can use"},
	} {
		code, body := send("/admin/logos/packs", url.Values{"first": {"pack"}}, tc.file, tc.data)
		if code != http.StatusBadRequest || !strings.Contains(body, tc.text) {
			t.Errorf("%s: status %d, want %q", tc.name, code, tc.text)
		}
		if strings.Contains(body, `name="pack_upload"`) {
			t.Errorf("%s: the form offers the refused file again", tc.name)
		}
	}
	if n := kept(dir); n != 0 {
		t.Errorf("%d refused files kept", n)
	}

	// A form that lacks a choice keeps the file, and sends it again.
	first := packZIP(t, "logos-main/united-kingdom/alpha-uk.png", "logos-main/bravo.png", "logos-main/france/charlie-fr.png", "logos-main/delta.svg")
	code, body := send("/admin/logos/packs", url.Values{}, "My logos.zip", first)
	token := strings.SplitN(strings.SplitN(body+`name="pack_upload" value=""`, `name="pack_upload" value="`, 2)[1], `"`, 2)[0]
	if code != http.StatusBadRequest || len(token) != 16 || !strings.Contains(body, "Uploaded: My_logos.zip, 1 KB.") {
		t.Fatalf("no choice: status %d, upload %q\n%s", code, token, body)
	}
	code, body = send("/admin/logos/packs", url.Values{"first": {"pack"}, "pack_upload": {token}}, "", nil)
	if code != http.StatusOK {
		t.Fatalf("add: status %d\n%s", code, body)
	}
	mustContain(t, "added", body, "Added My logos: it has a logo for 1 of your channels.", "<h1>My logos</h1>",
		"1 channel, by name alone", "3 logos, 1 KB", "1 SVG", "None ticked",
		"1 more channel would find a logo if you ticked France: nothing says which country it is from.")
	if got := ta.logoOf(c, "Bravo"); !store.IsPackPicture(got) || !strings.HasSuffix(got, "/bravo.png") {
		t.Errorf("Bravo's logo %q", got)
	}
	packs, err := ta.st.LogoPacks(ctx)
	if err != nil || len(packs) != 1 || kept(dir) != 1 {
		t.Fatalf("packs %+v, %v; %d files", packs, err, kept(dir))
	}
	mustContain(t, "Bravo's panel", ta.do("GET", fmt.Sprintf("/admin/lineup?edit=%d", ta.entryID(c, "Bravo")), nil, c).Body.String(),
		"From the logo pack My logos.")

	// Countries.
	page := fmt.Sprintf("/admin/logos/packs/%d", packs[0].ID)
	mustContain(t, "the pack's page", ta.do("GET", page, nil, c).Body.String(), `value="gb"> <span class="c-name">United Kingdom</span>`,
		"1 logo, would fit 1 channel")
	body = ta.do("POST", page+"/countries", url.Values{"csrf": {csrf}, "country": {"gb"}}, c, hx...).Body.String()
	mustContain(t, "a country ticked", body, "Saved. It has a logo for 2 of your channels, 2 of them by their names alone.", "United Kingdom ticked")
	if got := ta.logoOf(c, "Alpha"); !strings.HasSuffix(got, "/alpha-uk.png") {
		t.Errorf("Alpha's logo %q", got)
	}

	// A second pack, before the first.
	code, body = send("/admin/logos/packs", url.Values{"first": {"provider"}, "name": {"Second"}}, "b.zip", packZIP(t, "bravo.png"))
	if code != http.StatusOK {
		t.Fatalf("a second pack: status %d\n%s", code, body)
	}
	mustContain(t, "a second pack", body, "Added Second", "The last of 2. Where two of them have a logo for a channel, the first one&#39;s shows.")
	if v, _ := ta.st.LogoSource(ctx); v != store.LogosFromSource {
		t.Errorf("the choice sent with a pack: %q", v)
	}
	packs, _ = ta.st.LogoPacks(ctx)
	second := fmt.Sprintf("/admin/logos/packs/%d", packs[1].ID)
	mustContain(t, "moved up", ta.do("POST", second+"/up", url.Values{"csrf": {csrf}}, c, hx...).Body.String(), "Moved Second up.")
	if got := ta.logoOf(c, "Bravo"); !strings.HasPrefix(got, fmt.Sprintf("pack:%d/", packs[1].ID)) {
		t.Errorf("Bravo's logo with Second first: %q", got)
	}
	mustContain(t, "off", ta.do("POST", second+"/off", url.Values{"csrf": {csrf}}, c, hx...).Body.String(), "Turned Second off", "None while it is off", "Turn it on")
	if got := ta.logoOf(c, "Bravo"); !strings.HasPrefix(got, fmt.Sprintf("pack:%d/", packs[0].ID)) {
		t.Errorf("Bravo's logo with Second off: %q", got)
	}
	mustContain(t, "on", ta.do("POST", second+"/on", url.Values{"csrf": {csrf}}, c, hx...).Body.String(), "Turned Second on.")

	// A name taken, a new file, and a file that went.
	code, body = send(second, url.Values{"name": {"My logos"}}, "", nil)
	if code != http.StatusConflict || !strings.Contains(body, "Another pack has that name.") {
		t.Errorf("a name taken: status %d", code)
	}
	code, body = send(second, url.Values{"name": {"Second"}}, "c.zip", packZIP(t, "bravo.png", "delta.png"))
	if code != http.StatusOK || !strings.Contains(body, "Put the newer file in: it holds 2 logos, and has one for 2 of your channels.") {
		t.Errorf("a new file: status %d\n%s", code, body)
	}
	if n := kept(dir); n != 2 {
		t.Errorf("%d files kept after one was replaced", n)
	}
	p, _ := ta.st.LogoPack(ctx, packs[1].ID)
	if err := os.Remove(filepath.Join(dir, p.File)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a file that went", ta.do("GET", second, nil, c).Body.String(), "Its file is no longer in the data folder", "None: its file is gone")

	// Deleting.
	mustContain(t, "the question", ta.do("GET", page, nil, c).Body.String(), "Delete My logos and its file? 1 channel shows a logo from it now")
	mustContain(t, "deleted", ta.do("POST", second+"/delete", url.Values{"csrf": {csrf}}, c, hx...).Body.String(), "Deleted Second.")
	ta.do("POST", page+"/delete", url.Values{"csrf": {csrf}}, c)
	if packs, _ := ta.st.LogoPacks(ctx); len(packs) != 0 || kept(dir) != 0 || ta.logoOf(c, "Alpha") != "" {
		t.Errorf("after deleting both: %+v, %d files, Alpha's logo %q", packs, kept(dir), ta.logoOf(c, "Alpha"))
	}

	// What the page refuses.
	for _, tc := range []struct {
		method, target string
		form           url.Values
		status         int
	}{
		{"GET", page, nil, http.StatusNotFound},
		{"GET", "/admin/logos/packs/one", nil, http.StatusNotFound},
		{"POST", page + "/delete", url.Values{"csrf": {csrf}}, http.StatusNotFound},
		{"POST", "/admin/logos/source", url.Values{"csrf": {csrf}, "first": {"nobody"}}, http.StatusBadRequest},
		{"POST", "/admin/logos/source", url.Values{"csrf": {"wrong"}, "first": {"guide"}}, http.StatusForbidden},
	} {
		if rec := ta.do(tc.method, tc.target, tc.form, c); rec.Code != tc.status {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.target, rec.Code, tc.status)
		}
	}
	mustContain(t, "the choice", ta.do("POST", "/admin/logos/source", url.Values{"csrf": {csrf}, "first": {"guide"}}, c, hx...).Body.String(),
		"Channels show their guide&#39;s logos where those load.", `<option value="guide" selected>`)
}

// entryID returns the ID of a channel of withLineup.
func (ta *testAdmin) entryID(c *http.Cookie, name string) int64 {
	chs, _ := ta.channels(c, "")
	return chs[name].ID
}

// TestLogoPacksAPI checks the packs in the admin API (D184).
func TestLogoPacksAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, dir := ta.withPacks()
	h := []string{csrfHeader, csrf}
	for name, files := range map[string][]string{"One": {"uk/alpha.png", "bravo.png"}, "Two": {"bravo.png"}} {
		if rec := ta.sendFileForm("/admin/logos/packs", packFiles.file, url.Values{"csrf": {csrf}, "first": {"pack"}, "name": {name}}, name+".zip",
			packZIP(t, files...), c); rec.Code != http.StatusOK {
			t.Fatalf("add %s: status %d", name, rec.Code)
		}
	}
	list := func() map[string]apiPack {
		t.Helper()
		var body struct{ Packs []apiPack }
		rec := ta.apiDo("GET", "logo-packs", "", c)
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("list: status %d, %v", rec.Code, err)
		}
		out := map[string]apiPack{}
		for i, p := range body.Packs {
			if p.Position != i+1 {
				t.Errorf("pack %d has position %d", i, p.Position)
			}
			out[p.Name] = p
		}
		return out
	}
	one := list()["One"]
	if one.Pictures != 2 || one.File != "One.zip" || one.FileGone || !one.Enabled || one.ReplacedAt != nil || one.Matches.ByNameAlone > 1 ||
		len(one.Countries) != 1 || one.Countries[0] != (apiPackCountry{"gb", "United Kingdom", 1, false, 1}) {
		t.Errorf("One %+v", one)
	}
	path := fmt.Sprintf("logo-packs/%d", one.ID)
	rec := ta.apiDo("PATCH", path, `{"name": "First", "position": 1, "countries": ["GB"]}`, c, h...)
	var got apiPack
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.Name != "First" || got.Position != 1 ||
		!got.Countries[0].Ticked || got.Matches != (apiPackMatches{ByNameAlone: 2}) {
		t.Errorf("change: status %d, %s", rec.Code, rec.Body)
	}
	if read := ta.apiDo("GET", path, "", c); read.Code != http.StatusOK || read.Body.String() != rec.Body.String() {
		t.Errorf("read: status %d, %s", read.Code, read.Body)
	}
	for _, tc := range []struct {
		path, body string
		status     int
		code       string
	}{
		{path, `{}`, http.StatusBadRequest, "bad_json"},
		{path, `{"colour": "red"}`, http.StatusBadRequest, "bad_json"},
		{path, `{"name": " "}`, http.StatusBadRequest, "bad_name"},
		{path, `{"name": "Two"}`, http.StatusConflict, "name_taken"},
		{path, `{"position": 0}`, http.StatusBadRequest, "bad_position"},
		{path, `{"countries": ["gb", "zz"]}`, http.StatusBadRequest, "bad_countries"},
		{"logo-packs/999", `{"enabled": false}`, http.StatusNotFound, "not_found"},
		{"settings", `{"logo_source": "nobody"}`, http.StatusBadRequest, "bad_json"},
	} {
		apiErrorOf(t, ta.apiDo("PATCH", tc.path, tc.body, c, h...), tc.status, tc.code)
	}
	if after := list()["First"]; !after.Countries[0].Ticked || after.Position != 1 {
		t.Errorf("a refused change changed the pack: %+v", after)
	}
	rec = ta.apiDo("PATCH", "settings", `{"logo_source": "guide"}`, c, h...)
	if v, _ := ta.st.LogoSource(context.Background()); rec.Code != http.StatusOK || v != store.LogosFromGuide {
		t.Errorf("logo_source: status %d, %q", rec.Code, v)
	}
	if rec := ta.apiDo("DELETE", path, "", c, h...); rec.Code != http.StatusNoContent || kept(dir) != 1 {
		t.Errorf("delete: status %d, %d files", rec.Code, kept(dir))
	}
	apiErrorOf(t, ta.apiDo("DELETE", path, "", c, h...), http.StatusNotFound, "not_found")

	// The support bundle.
	mustContain(t, "logos.txt", ta.bundleFiles(c)["logos.txt"], "First: guide", "Two (ID", "1 of 1", "gone: false", "None ticked")
}
