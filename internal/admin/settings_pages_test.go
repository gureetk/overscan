// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestPortalAddresses(t *testing.T) {
	for _, tc := range []struct{ host, listen, mag, stalker string }{
		{"192.0.2.20:8080", ":8080", "http://192.0.2.20:8080/c/", "http://192.0.2.20:8080/stalker_portal/c/"},
		{"192.0.2.20:9090", ":8080", "http://192.0.2.20:8080/c/", "http://192.0.2.20:8080/stalker_portal/c/"}, // the admin on its own port
		{"overscan.lan", "0.0.0.0:8080", "http://overscan.lan:8080/c/", "http://overscan.lan:8080/stalker_portal/c/"},
		{"[2001:db8::1]:9090", "[::]:8080", "http://[2001:db8::1]:8080/c/", "http://[2001:db8::1]:8080/stalker_portal/c/"},
		{"admin.lan:9090", "192.0.2.5:8080", "http://192.0.2.5:8080/c/", "http://192.0.2.5:8080/stalker_portal/c/"},
		{"overscan.lan", "", "", ""},
		{"overscan.lan", "8080", "", ""},
		{"", ":8080", "", ""},
	} {
		mag, stalker := portalAddresses(tc.host, tc.listen)
		if mag != tc.mag || stalker != tc.stalker {
			t.Errorf("%q, %q: %q and %q, want %q and %q", tc.host, tc.listen, mag, stalker, tc.mag, tc.stalker)
		}
	}
}

// The Settings tab opens its first page, each page is marked in the list at
// their side, and each shows what belongs to it.
func TestSettingsPages(t *testing.T) {
	ta := newTestAdmin(t)
	inZone(t, "Europe/Paris")
	c, _ := ta.withLineup()
	ta.UseSupport(Support{Listen: ":8080", Facts: []Fact{{Name: "Data directory", Value: "/var/lib/overscan"}, {Name: "ffmpeg", Value: "6.1.1 at /usr/bin/ffmpeg"}}})
	ta.UseStreams(fakeStreams{})
	want := map[string][]string{
		"playback":   {"<h1>Playback</h1>", "Repair every channel"},
		"converting": {"<h1>Converting</h1>", `action="/admin/settings/transcode"`},
		"parental":   {"<h1>Parental lock</h1>", `action="/admin/settings/pin"`},
		"tv":         {"<h1>On the TV</h1>", `id="themes"`, `action="/admin/settings/radio"`},
		"details":    {"<h1>Film details</h1>", `action="/admin/settings/tmdb"`},
		"server": {"<h1>This server</h1>", "<dt>Version</dt><dd>test</dd>", "<dt>Data directory</dt><dd>/var/lib/overscan</dd>",
			"<dt>ffmpeg</dt><dd>6.1.1 at /usr/bin/ffmpeg</dd>", "<dd>http://example.com:8080/c/</dd>", `data-copy="http://example.com:8080/c/"`,
			"<dd>http://example.com:8080/stalker_portal/c/</dd>", "By this server's clock, Europe/Paris (UTC&#43;1).", "running for"},
		"backups": {"<h1>Backups</h1>", "overscan backup"},
		"sign-in": {"<h1>Your sign-in</h1>", `href="/admin/password"`},
		"help":    {"<h1>Help</h1>", `href="/admin/support-bundle" download`, `href="/admin/capture"`},
	}
	for _, p := range settingsPages {
		rec := ta.do("GET", p.Path, nil, c)
		if rec.Code != http.StatusOK || want[p.Key] == nil {
			t.Fatalf("%s: status %d", p.Path, rec.Code)
		}
		body := rec.Body.String()
		mustContain(t, p.Path, body, append(want[p.Key], `<a href="/admin/settings" aria-current="page">Settings</a>`,
			`<a href="`+p.Path+`" aria-current="page">`+p.Name+`</a>`, "<title>"+p.Name+", Settings – Overscan</title>")...)
		if n := strings.Count(body, "<h1>"); n != 1 {
			t.Errorf("%s: %d first headings", p.Path, n)
		}
	}
	mustContain(t, "the tab", ta.do("GET", "/admin/settings", nil, c).Body.String(), "<h1>Playback</h1>", `at-index`)
	if rec := ta.do("GET", "/admin/settings/nothing", nil, c); rec.Code != http.StatusNotFound {
		t.Errorf("a page that there is not: status %d", rec.Code)
	}
	// Where the page was before D187.
	if rec := ta.do("GET", "/admin/transcoding", nil, c); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/settings/converting" {
		t.Errorf("the old page: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}

	// The password page belongs to Your sign-in.
	mustContain(t, "the password page", ta.do("GET", "/admin/password", nil, c).Body.String(),
		`<a href="/admin/settings/sign-in" aria-current="page">Your sign-in</a>`, `<p class="crumbs"><a href="/admin/settings/sign-in">Your sign-in</a></p>`)

	// Signed out, there is no page.
	for _, path := range []string{"/admin/settings", "/admin/settings/server", "/admin/transcoding"} {
		if rec := ta.do("GET", path, nil, nil); rec.Code != http.StatusSeeOther {
			t.Errorf("%s signed out: status %d", path, rec.Code)
		}
	}
}

// Each form of the Settings tab answers with the page that holds it, and
// each of its pages' forms is known.
func TestSettingsFormsComeBackToTheirPage(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	form := regexp.MustCompile(`action="/admin/settings/([a-z-]+)`)
	for _, p := range settingsPages {
		for _, m := range form.FindAllStringSubmatch(ta.do("GET", p.Path, nil, c).Body.String(), -1) {
			if p.Key == "converting" {
				if m[1] != "transcode" && m[1] != "server-transcode" {
					t.Errorf("%s has the form %s", p.Path, m[1])
				}
			} else if p.Key == "backups" {
				if m[1] != "backups" {
					t.Errorf("%s has the form %s", p.Path, m[1])
				}
			} else if settingsForms[m[1]] != p.Key {
				t.Errorf("%s has the form %s, which answers with %q", p.Path, m[1], settingsForms[m[1]])
			}
		}
	}
	for path, want := range map[string]string{"radio": "tv", "adult": "parental", "repair": "playback", "tmdb-pictures": "details",
		"transcode": "converting", "server-transcode": "converting"} {
		data := url.Values{"csrf": {csrf}, "adult": {"lock"}, "at_once": {"0"}}
		rec := ta.do("POST", "/admin/settings/"+path, data, c)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/settings/"+want {
			t.Errorf("%s: status %d, to %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestStaticFilesCarryTags(t *testing.T) {
	ta := newTestAdmin(t)
	rec := ta.do("GET", "/admin/static/fonts/radio-canada.woff2", nil, nil)
	tag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || tag == "" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("a font: status %d, ETag %q, Cache-Control %q", rec.Code, tag, rec.Header().Get("Cache-Control"))
	}
	if rec := ta.do("GET", "/admin/static/fonts/radio-canada.woff2", nil, nil, "If-None-Match", tag); rec.Code != http.StatusNotModified {
		t.Errorf("asked again with its tag: status %d", rec.Code)
	}
	css := ta.do("GET", ta.assetPath("admin.css"), nil, nil)
	if !strings.Contains(css.Header().Get("Cache-Control"), "immutable") || !strings.Contains(css.Body.String(), `url("fonts/radio-canada.woff2")`) {
		t.Errorf("the styles: Cache-Control %q", css.Header().Get("Cache-Control"))
	}
}
