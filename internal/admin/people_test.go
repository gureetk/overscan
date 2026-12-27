// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/store"
)

// A page's address says all that it shows, and is read back from the form
// that carries it.
func TestPeopleViews(t *testing.T) {
	for _, v := range []peopleView{
		{Page: pagePerson, Person: 1},
		{Page: pagePerson, Person: 12, Device: boxMAC},
		{Page: pageAdd},
		{Page: pageAdd, Person: 2},
		{Page: pageAdd, Person: 2, App: true},
		{Page: pageNew},
		{Page: pageMessages},
		{Page: pageMessages, Device: boxMAC},
		{Page: pageApps},
		{Page: pageAway},
	} {
		if got, ok := peopleViewOf(v.URL()); !ok || got != v {
			t.Errorf("%q reads as %+v, %v, want %+v", v.URL(), got, ok, v)
		}
	}
	for _, address := range []string{"", "https://elsewhere.example/", "/admin/", "/admin/lineup", "/admin/accounts/0", "/admin/accounts/1/pin", "%zz"} {
		if got, ok := peopleViewOf(address); ok {
			t.Errorf("%q is a page of the tab: %+v", address, got)
		}
	}
	// A MAC address that is none is left out of the view, and so of the page.
	if got, ok := peopleViewOf(`/admin/accounts/1?device="><script>`); !ok || got.Device != "" {
		t.Errorf("got %+v, %v", got, ok)
	}
}

// A person's page lists their devices with what each plays, and what plays
// through a login or links; the side counts who watches.
func TestPersonsDevices(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, _ := ta.withActivity()
	ctx := context.Background()
	d := ta.device("00:1A:79:00:00:01")
	sam, err := ta.st.AddAccount(ctx, "Sam")
	if err != nil {
		t.Fatal(err)
	}
	for mac, label := range map[string]string{"00:1A:79:00:00:21": "Attic", "00:1A:79:00:00:22": "Bedroom"} {
		if _, err := ta.st.ApproveDevice(ctx, mac, householdAccount, label); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ta.st.SeeDevice(ctx, "00:1A:79:00:00:22", "MAG322", ta.clock.Add(-26*time.Hour)); err != nil {
		t.Fatal(err)
	}
	src := ta.sourceID("main")
	ta.UseStreams(fakeStreams{
		{ID: "a", Kind: hub.PlaysChannel, DeviceID: d.ID, AccountID: householdAccount, EntryID: 1, SourceID: src, Source: "main", Channel: "Alpha",
			Started: ta.clock.Add(-20 * time.Minute), Playing: true},
		{ID: "b", Kind: hub.PlaysChannel, Player: "VLC", AccountID: sam.ID, EntryID: 1, SourceID: src, Source: "main", Channel: "Alpha",
			Started: ta.clock.Add(-5 * time.Minute), Playing: true},
	})
	body := ta.do("GET", "/admin/accounts/1", nil, c).Body.String()
	mustContain(t, "the household's page", body, `<span class="side-name">Household</span><span class="aside on">1 watching</span>`,
		`<span class="side-name">Sam</span><span class="aside on">1 watching</span>`, ">Living room</a>", "ince "+clockText(ta.clock.Add(-20*time.Minute)),
		"Has not connected yet", "Off since yesterday", "1 in use now.")
	mustNotContain(t, "the household's page", body, "<td class=\"what\">TV app</td>")
	if a, b, l := strings.Index(body, ">Attic</a>"), strings.Index(body, ">Bedroom</a>"), strings.Index(body, ">Living room</a>"); a < 0 || a > b || b > l {
		t.Errorf("the devices are not in the order of their names: %d, %d, %d", a, b, l)
	}
	body = ta.do("GET", fmt.Sprintf("/admin/accounts/%d", sam.ID), nil, c).Body.String()
	mustContain(t, "Sam's page", body, `<td class="what">TV app</td>`, "ince "+clockText(ta.clock.Add(-5*time.Minute)))
	mustNotContain(t, "Sam's page", body, ">Living room</a>")
}

// A device opens beside its person's page, at an address of its own; one
// that is somebody else's does not.
func TestDevicePanel(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.pairedBoxes()
	sam, err := ta.st.AddAccount(context.Background(), "Sam")
	if err != nil {
		t.Fatal(err)
	}
	device := "?device=" + url.QueryEscape(boxMAC)
	mustContain(t, "with the device open", ta.do("GET", "/admin/accounts/1"+device, nil, c).Body.String(), `<aside id="device-panel" class="drawer`,
		`value="Living room"`, `<label for="d-account">Whose</label>`, `<a class="panel-close" href="/admin/accounts/1"`)
	mustNotContain(t, "somebody else's page", ta.do("GET", fmt.Sprintf("/admin/accounts/%d%s", sam.ID, device), nil, c).Body.String(), "<aside")
	rec := ta.do("GET", "/admin/devices/"+boxMAC+"/panel", nil, c)
	if body := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || !strings.HasPrefix(body, `<aside id="device-panel"`) {
		t.Errorf("the panel alone: status %d, %q", rec.Code, body)
	}
	// Turned away, it has no panel, and a page of its own lists it.
	back := "/admin/accounts/1" + device
	rec = ta.do("POST", "/admin/devices/"+boxMAC+"/block", url.Values{"csrf": {csrf}, "back": {back}}, c, "HX-Request", "true")
	mustContain(t, "after turning it away", rec.Body.String(), "Turned Living room ("+boxMAC+") away.", `<a href="/admin/devices/away">Turned away<span class="aside">1</span>`)
	mustNotContain(t, "after turning it away", rec.Body.String(), "<aside")
	for _, mac := range []string{boxMAC, "00:1A:79:00:00:77", "nonsense"} {
		if rec := ta.do("GET", "/admin/devices/"+mac+"/panel", nil, c); rec.Code != http.StatusNotFound {
			t.Errorf("the panel of %s: status %d", mac, rec.Code)
		}
	}
	mustContain(t, "those turned away", ta.do("GET", "/admin/devices/away", nil, c).Body.String(), "<strong>Living room</strong>", `action="/admin/devices/`+boxMAC+`/approve"`)
	rec = ta.do("POST", "/admin/devices/"+boxMAC+"/approve", url.Values{"csrf": {csrf}, "back": {"/admin/devices/away"}, "account": {"1"}}, c, "HX-Request", "true")
	if rec.Code != http.StatusOK || ta.device(boxMAC).State != store.DeviceApproved || rec.Header().Get("HX-Push-Url") != "/admin/accounts/1" {
		t.Errorf("letting it in again: status %d, to %q", rec.Code, rec.Header().Get("HX-Push-Url"))
	}
	mustContain(t, "with nothing turned away", ta.do("GET", "/admin/devices/away", nil, c).Body.String(), "Nothing is turned away.")
}

// The pages say when a TV app last used a person's login and links.
func TestWhenTVAppsWereLetIn(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ctx := context.Background()
	for _, step := range []struct {
		path string
		form url.Values
	}{
		{"/admin/accounts/outputs/on", url.Values{"on": {"1"}}},
		{"/admin/accounts/1/login", url.Values{"username": {"home"}, "password": {"correct-horse"}}},
		{"/admin/accounts/1/playlist", url.Values{"on": {"1"}}},
	} {
		step.form.Set("csrf", csrf)
		if rec := ta.do("POST", step.path, step.form, c, "HX-Request", "true"); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", step.path, rec.Code)
		}
	}
	page := func() string { return ta.do("GET", "/admin/accounts/1", nil, c).Body.String() }
	if n := strings.Count(page(), "Not used yet."); n != 2 {
		t.Errorf("%d say that they were never used, want the login and the links", n)
	}
	acct, err := ta.st.Account(ctx, householdAccount)
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.st.NoteAccountUse(ctx, acct, false, ta.clock.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := ta.st.NoteAccountUse(ctx, acct, true, ta.clock.AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the page", page(), "Last used within the hour.", "Last used yesterday at 10:00.", `<span class="muted">Last used within the hour</span>`)
	mustContain(t, "TV apps", ta.do("GET", "/admin/accounts/outputs", nil, c).Body.String(), "<td>Last used within the hour.</td>", "<td>Last used yesterday at 10:00.</td>")
}

// Adding a TV app makes the login or the links there, for anyone.
func TestAddATVApp(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	sam, err := ta.st.AddAccount(context.Background(), "Sam O'Neil")
	if err != nil {
		t.Fatal(err)
	}
	at := fmt.Sprintf("/admin/devices/new?app=1&for=%d", sam.ID)
	body := ta.do("GET", at, nil, c).Body.String()
	mustContain(t, "the page", body, `<label for="app-person">Whose is it?</label>`, `value="sam.oneil"`, "they are off for everyone",
		fmt.Sprintf(`action="/admin/accounts/%d/login"`, sam.ID))
	rec := ta.do("POST", fmt.Sprintf("/admin/accounts/%d/login", sam.ID), url.Values{"csrf": {csrf}, "back": {at}, "username": {"sam.oneil"}, "password": {"abcd-efgh-jkmn"}},
		c, "HX-Request", "true")
	mustContain(t, "after making the login", rec.Body.String(), "<h1>Add a device</h1>", `<span class="line-text strong">abcd-efgh-jkmn</span>`)
	if got, ok := peopleViewOf(rec.Header().Get("HX-Replace-Url")); !ok || got != (peopleView{Page: pageAdd, Person: sam.ID, App: true}) {
		t.Errorf("the address after: %q", rec.Header().Get("HX-Replace-Url"))
	}
	if rec := ta.do("GET", "/admin/devices/new?app=1&for=99", nil, c); rec.Code != http.StatusNotFound {
		t.Errorf("for nobody: status %d", rec.Code)
	}
}

// A password that the page makes up can be a login's, and is never the same.
func TestMadeUpPassword(t *testing.T) {
	form := regexp.MustCompile(`^([a-z2-9]{4}-){2}[a-z2-9]{4}$`)
	seen := map[string]bool{}
	for range 200 {
		p := madeUpPassword()
		if !form.MatchString(p) || strings.ContainsAny(p, "ilo01") || seen[p] {
			t.Fatalf("got %q", p)
		}
		if err := checkOutputPassword(p); err != nil {
			t.Fatalf("%q: %v", p, err)
		}
		seen[p] = true
	}
}
