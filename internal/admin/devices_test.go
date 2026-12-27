// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Fictional devices.
const (
	boxMAC    = "00:1A:79:00:00:01" // a box running the MAG page, waiting with a code
	clientMAC = "00:1A:79:00:00:02" // a Stalker client, waiting without one
	boxCode   = "246810"
)

// waitingDevices records a box that asks to be paired and a Stalker client
// that has connected.
func (ta *testAdmin) waitingDevices() {
	ta.t.Helper()
	ctx := context.Background()
	if _, err := ta.st.RequestPairing(ctx, boxMAC, "MAG322", boxCode, store.HashSecret("box secret"), ta.clock); err != nil {
		ta.t.Fatal(err)
	}
	if _, err := ta.st.SeeDevice(ctx, clientMAC, "", ta.clock); err != nil {
		ta.t.Fatal(err)
	}
}

func (ta *testAdmin) device(mac string) store.Device {
	ta.t.Helper()
	d, err := ta.st.Device(context.Background(), mac)
	if err != nil {
		ta.t.Fatal(err)
	}
	return d
}

// Adding a device begins with those that wait to join, each with what lets
// it in, and then with the digits that a box shows.
func TestAddADevice(t *testing.T) {
	ta := newTestAdmin(t)
	ta.UseSupport(Support{Listen: ":8080"})
	ta.setPassword("correct horse")
	c, _ := ta.signIn("correct horse")
	ta.waitingDevices()

	rec := ta.do("GET", "/admin/devices/new", nil, c)
	if rec.Code != http.StatusOK {
		t.Errorf("status %d", rec.Code)
	}
	mustContain(t, "the page", rec.Body.String(), "<h1>Add a device</h1>", "A new box wants to join", "A TV app wants to join", clientMAC,
		`title="2 waiting to join"`, `<b class="code">246 810</b>`, `<input id="join-code" class="code-field" name="code"`,
		`action="/admin/devices/approve"`, `<option value="new">Someone new</option>`, "http://example.com:8080/c/", "http://example.com:8080/stalker_portal/c/")

	// The waiting list, which the page refreshes, comes on its own.
	rec = ta.do("GET", "/admin/devices/waiting", nil, c)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(body), `<section id="waiting"`) || !strings.Contains(body, "246 810") || strings.Contains(body, "<html") {
		t.Errorf("waiting list: status %d, %q", rec.Code, body)
	}
	// With it comes the bar's count, which htmx puts in place.
	mustContain(t, "the waiting list", body, `<a id="nav-people" hx-swap-oob="true"`, `<a id="tab-people" hx-swap-oob="true"`, `title="2 waiting to join"`)

	// As the digits are typed, the page says which box shows them.
	for code, want := range map[string]string{
		"246810":  "Found it: a MAG322 that asked to join just now.",
		"246 810": "Found it: a MAG322 that asked to join just now.",
		"135791":  "No box shows these digits.",
		"2468":    `role="status"></p>`,
		"":        `role="status"></p>`,
	} {
		rec = ta.do("GET", "/admin/devices/found?code="+url.QueryEscape(code), nil, c)
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(body), `<p id="join-found"`) || !strings.Contains(body, want) {
			t.Errorf("the digits %q: status %d, %q, want %q", code, rec.Code, body, want)
		}
	}
}

// The addresses that listed the devices and the accounts go to the
// household's page, which has both.
func TestOldPeopleAddresses(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, _ := ta.signIn("correct horse")
	for _, path := range []string{"/admin/devices", "/admin/accounts"} {
		if rec := ta.do("GET", path, nil, c); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/accounts/1" {
			t.Errorf("%s: status %d, to %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

// A waiting box's request to pair says when it was made, where a
// device is added and on Home, so that the administrator can tell the box
// in front of them from a request that has waited.
func TestAWaitingRequestSaysWhenItWasMade(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, _ := ta.signIn("correct horse")
	ta.waitingDevices()
	if _, err := ta.st.RequestPairing(context.Background(), "00:1A:79:00:00:03", "MAG322", "864209",
		store.HashSecret("an older secret"), ta.clock.Add(-3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/admin/devices/new", "/admin/devices/waiting", "/admin/"} {
		body := ta.do("GET", path, nil, c).Body.String()
		for _, want := range []string{"asked to pair just now", "asked to pair 3 minutes ago"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		// The Stalker client that sent no request to pair has no such time.
		if n := strings.Count(body, "asked to pair"); n != 2 {
			t.Errorf("%s says when %d requests were made, want 2", path, n)
		}
	}
}

func TestPairABoxByItsCode(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.waitingDevices()

	rec := ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "code": {"135791"}}, c)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "No box is waiting with the code 135791.") {
		t.Errorf("unknown code: status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `value="135791"`) {
		t.Error("the code typed is not kept after a mistake")
	}
	// Nobody is added for a box that does not wait.
	rec = ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "code": {"135791"}, "account": {"new"}, "new_person": {"Sam"}}, c)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `value="Sam"`) || len(ta.accountsByName()) != 1 {
		t.Errorf("a new person for an unknown code: status %d, accounts %v", rec.Code, ta.accountsByName())
	}
	rec = ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "code": {"12ab"}}, c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "A code has six digits.") {
		t.Errorf("bad code: status %d", rec.Code)
	}

	rec = ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "code": {" " + boxCode + " "}, "label": {"Living room"}}, c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/accounts/1" {
		t.Fatalf("status %d, location %q", rec.Code, rec.Header().Get("Location"))
	}
	d := ta.device(boxMAC)
	if d.State != store.DeviceApproved || !d.Paired() || d.Label != "Living room" || d.AccountID != householdAccount || d.PairingCode != "" {
		t.Errorf("after pairing: %+v", d)
	}
}

// A box can be let in for someone who is added with it. The page of that
// person comes next.
func TestPairABoxForSomeoneNew(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.waitingDevices()
	form := func(name string) url.Values {
		return url.Values{"csrf": {csrf}, "code": {"246 810"}, "account": {"new"}, "new_person": {name}, "label": {"Study"}}
	}
	rec := ta.do("POST", "/admin/devices/pair", form(" "), c, "HX-Request", "true")
	if rec.Code != http.StatusBadRequest || ta.device(boxMAC).State != store.DevicePending || len(ta.accountsByName()) != 1 {
		t.Errorf("someone without a name: status %d, %+v", rec.Code, ta.device(boxMAC))
	}
	rec = ta.do("POST", "/admin/devices/pair", form("Sam"), c, "HX-Request", "true")
	sam := ta.accountsByName()["Sam"]
	if d := ta.device(boxMAC); rec.Code != http.StatusOK || sam.ID == 0 || d.AccountID != sam.ID || !d.Paired() || d.Label != "Study" {
		t.Fatalf("status %d, %+v, the device %+v", rec.Code, sam, d)
	}
	mustContain(t, "the page after", rec.Body.String(), "<h1>Sam</h1>", "Let Study ("+boxMAC+") in.", `title="1 waiting to join"`)
	if got, want := rec.Header().Get("HX-Push-Url"), fmt.Sprintf("/admin/accounts/%d", sam.ID); got != want {
		t.Errorf("the address after: %q, want %q", got, want)
	}
}

func TestDeviceActionsWithHTMX(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.waitingDevices()
	hx := []string{"HX-Request", "true"}

	rec := ta.do("POST", "/admin/devices/"+clientMAC+"/approve", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Let "+clientMAC+" in.") {
		t.Errorf("approve: status %d", rec.Code)
	}
	if d := ta.device(clientMAC); d.State != store.DeviceApproved || d.Paired() {
		t.Errorf("after approving: %+v", d)
	}

	open := "/admin/accounts/1?device=" + url.QueryEscape(clientMAC)
	rec = ta.do("POST", "/admin/devices/"+clientMAC+"/save", url.Values{"csrf": {csrf}, "back": {open}, "label": {"Phone"}}, c, hx...)
	if rec.Code != http.StatusOK || ta.device(clientMAC).Label != "Phone" || !strings.Contains(rec.Body.String(), `<h2 id="panel-title">Phone</h2>`) {
		t.Errorf("label: status %d, %q", rec.Code, ta.device(clientMAC).Label)
	}
	rec = ta.do("POST", "/admin/devices/"+clientMAC+"/save", url.Values{"csrf": {csrf}, "back": {open}, "label": {strings.Repeat("x", 101)}}, c, hx...)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "at most 100 characters") {
		t.Errorf("long label: status %d", rec.Code)
	}

	rec = ta.do("POST", "/admin/devices/"+clientMAC+"/block", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusOK || ta.device(clientMAC).State != store.DeviceBlocked || !strings.Contains(rec.Body.String(), "Turned Phone ("+clientMAC+") away.") {
		t.Errorf("block: status %d", rec.Code)
	}

	rec = ta.do("POST", "/admin/devices/"+clientMAC+"/remove", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Removed "+clientMAC+".") {
		t.Errorf("remove: status %d", rec.Code)
	}
	if _, err := ta.st.Device(context.Background(), clientMAC); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the device survived: %v", err)
	}
	rec = ta.do("POST", "/admin/devices/"+clientMAC+"/remove", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusNotFound {
		t.Errorf("removing it again: status %d", rec.Code)
	}
	if rec = ta.do("POST", "/admin/devices/"+clientMAC+"/explode", url.Values{"csrf": {csrf}}, c, hx...); rec.Code != http.StatusNotFound {
		t.Errorf("unknown action: status %d", rec.Code)
	}
}

func TestApproveAMACAddressBeforeItConnects(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")

	rec := ta.do("POST", "/admin/devices/approve", url.Values{"csrf": {csrf}, "mac": {"not a mac"}}, c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "is not a MAC address") {
		t.Errorf("bad MAC: status %d", rec.Code)
	}
	rec = ta.do("POST", "/admin/devices/approve", url.Values{"csrf": {csrf}, "mac": {"00-1a-79-00-00-09"}, "label": {"Tablet"}}, c)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if d := ta.device("00:1A:79:00:00:09"); d.State != store.DeviceApproved || d.Label != "Tablet" {
		t.Errorf("got %+v", d)
	}
	rec = ta.do("POST", "/admin/devices/approve", url.Values{"csrf": {csrf}, "mac": {"00:1A:79:00:00:09"}, "account": {"7"}}, c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Choose whose it is.") {
		t.Errorf("unknown account: status %d", rec.Code)
	}
}

func TestDeviceActionsNeedTheCSRFToken(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, _ := ta.signIn("correct horse")
	ta.waitingDevices()
	if rec := ta.do("POST", "/admin/devices/pair", url.Values{"code": {boxCode}}, c); rec.Code != http.StatusForbidden {
		t.Errorf("status %d", rec.Code)
	}
	if ta.device(boxMAC).State != store.DevicePending {
		t.Error("the box was approved without the CSRF token")
	}
}

func TestReplacingAPairing(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ctx := context.Background()
	ta.waitingDevices()
	if _, err := ta.approveCode(ctx, boxCode, householdAccount, "Living room"); err != nil {
		t.Fatal(err)
	}
	// A box without the secret asks to be paired with the same MAC address.
	if _, err := ta.st.RequestPairing(ctx, boxMAC, "MAG322", "975310", store.HashSecret("another secret"), ta.clock); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the page", ta.do("GET", "/admin/devices/new", nil, c).Body.String(), "Living room asks to pair again",
		`The box that was paired under <span class="mac">`+boxMAC+"</span> stops working.", "Replace the pairing")
	ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "code": {"975310"}}, c)
	if d := ta.device(boxMAC); d.SecretHash != store.HashSecret("another secret") || d.PairingCode != "" {
		t.Errorf("the pairing was not replaced: %+v", d)
	}
}

// Approving a MAC address pairs nothing (D165): a box that waits with a
// code under the address goes on waiting until its code is let in.
func TestApprovingAMACAddressPairsNothing(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.waitingDevices()
	hx := []string{"HX-Request", "true"}

	rec := ta.do("POST", "/admin/devices/"+boxMAC+"/approve", url.Values{"csrf": {csrf}, "label": {"Phone"}}, c, hx...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Let Phone ("+boxMAC+") in. A box under this address waits with the code 246 810") {
		t.Errorf("approving the address: status %d", rec.Code)
	}
	d := ta.device(boxMAC)
	if d.State != store.DeviceApproved || d.Paired() || d.PairingCode != boxCode || d.PairingHash != store.HashSecret("box secret") {
		t.Errorf("after approving the address: %+v", d)
	}
	// The row still waits, with words of its own, and is not turned away
	// there: that would take the app away.
	body := ta.do("GET", "/admin/devices/new", nil, c).Body.String()
	mustContain(t, "the page", body, "A box asks to be paired under the address of Phone",
		`An app under <span class="mac">`+boxMAC+"</span> stops working.", `<b class="code">246 810</b>`, ">Pair it</button>")
	mustNotContain(t, "the page", body, `action="/admin/devices/`+boxMAC+`/block"`)
	home := ta.do("GET", "/admin/", nil, c).Body.String()
	if !strings.Contains(home, "A box asks to be paired under the address of Phone") || !strings.Contains(home, ">Pair it</button>") {
		t.Error("Home does not say that a box asks to be paired under an approved device's address")
	}

	rec = ta.do("POST", "/admin/devices/pair", url.Values{"csrf": {csrf}, "code": {boxCode}}, c, hx...)
	if d := ta.device(boxMAC); rec.Code != http.StatusOK || !d.Paired() || d.SecretHash != store.HashSecret("box secret") || d.Label != "Phone" {
		t.Errorf("after approving the code: status %d, %+v", rec.Code, d)
	}
}

// Unpairing mends a pairing without removing the device: the box's secret
// is forgotten, and the device waits for approval again with its label and
// account.
func TestUnpairABox(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ctx := context.Background()
	ta.waitingDevices()
	hx := []string{"HX-Request", "true"}
	if _, err := ta.approveCode(ctx, boxCode, householdAccount, "Living room"); err != nil {
		t.Fatal(err)
	}
	if _, err := ta.st.ApproveDevice(ctx, clientMAC, householdAccount, "Phone"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a paired box", ta.do("GET", "/admin/devices/"+boxMAC+"/panel", nil, c).Body.String(), `action="/admin/devices/`+boxMAC+`/unpair"`,
		"It plays nothing until you let in the code that its TV shows.")
	mustNotContain(t, "an app that is not paired", ta.do("GET", "/admin/devices/"+clientMAC+"/panel", nil, c).Body.String(), "/unpair")

	rec := ta.do("POST", "/admin/devices/"+boxMAC+"/unpair", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Unpaired Living room ("+boxMAC+"). It waits to join again: its TV shows a code.") {
		t.Errorf("unpair: status %d", rec.Code)
	}
	if d := ta.device(boxMAC); d.Paired() || d.State != store.DevicePending || d.Label != "Living room" || d.AccountID != householdAccount {
		t.Errorf("after unpairing: %+v", d)
	}
	rec = ta.do("POST", "/admin/devices/"+boxMAC+"/unpair", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Living room ("+boxMAC+") is not paired.") {
		t.Errorf("unpairing it again: status %d", rec.Code)
	}
	rec = ta.do("POST", "/admin/devices/00:1A:79:00:00:55/unpair", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unpairing a device that is not known: status %d", rec.Code)
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		10 * time.Second:        "just now",
		time.Minute:             "1 minute ago",
		5 * time.Minute:         "5 minutes ago",
		2 * time.Hour:           "2 hours ago",
		3 * 24 * time.Hour:      "3 days ago",
		45 * 24 * time.Hour:     "29 September 2026",
		-time.Duration(1 << 62): "never", // stands for the zero time below
	} {
		at := now.Add(-d)
		if d < 0 {
			at = time.Time{}
		}
		if got := ago(at, now); got != want {
			t.Errorf("%v ago: %q, want %q", d, got, want)
		}
	}
}

func TestDevicesAPI(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.waitingDevices()
	h := []string{csrfHeader, csrf}

	rec := ta.apiDo("GET", "devices", "", c)
	var list struct{ Devices []apiDevice }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list.Devices) != 2 {
		t.Fatalf("status %d, %s", rec.Code, rec.Body)
	}
	box := list.Devices[0]
	if box.MAC != boxMAC || box.State != "pending" || box.PairingCode == nil || *box.PairingCode != boxCode ||
		box.PairingRequestedAt == nil || box.AccountID != nil || box.Paired || box.Model != "MAG322" {
		t.Errorf("box %+v", box)
	}

	rec = ta.apiDo("POST", "pairings/"+boxCode+"/approve", `{"label": "Living room"}`, c, h...)
	var d apiDevice
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("approve code: status %d, %s", rec.Code, rec.Body)
	}
	if d.State != "approved" || !d.Paired || d.Label != "Living room" || d.AccountID == nil || *d.AccountID != 1 || d.PairingCode != nil {
		t.Errorf("approved box %+v", d)
	}
	apiErrorOf(t, ta.apiDo("POST", "pairings/"+boxCode+"/approve", "", c, h...), http.StatusNotFound, "no_such_code")
	apiErrorOf(t, ta.apiDo("POST", "pairings/12/approve", "", c, h...), http.StatusBadRequest, "bad_code")

	// Approving without a body.
	if rec = ta.apiDo("POST", "devices/"+clientMAC+"/approve", "", c, h...); rec.Code != http.StatusOK {
		t.Errorf("approve by MAC: status %d, %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("POST", "devices/"+clientMAC+"/approve", `{"account_id": 9}`, c, h...), http.StatusBadRequest, "no_account")
	apiErrorOf(t, ta.apiDo("POST", "devices/nonsense/approve", "", c, h...), http.StatusBadRequest, "bad_mac")
	apiErrorOf(t, ta.apiDo("POST", "devices/"+clientMAC+"/approve", "", c), http.StatusForbidden, "csrf")

	rec = ta.apiDo("PATCH", "devices/"+clientMAC, `{"label": "Phone"}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.Label != "Phone" {
		t.Errorf("label: status %d, %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", "devices/"+clientMAC, `{}`, c, h...), http.StatusBadRequest, "bad_json")
	apiErrorOf(t, ta.apiDo("PATCH", "devices/00:1A:79:00:00:77", `{"label": "x"}`, c, h...), http.StatusNotFound, "no_such_device")

	rec = ta.apiDo("POST", "devices/"+clientMAC+"/block", "", c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.State != "blocked" {
		t.Errorf("block: status %d, %s", rec.Code, rec.Body)
	}
	if rec = ta.apiDo("DELETE", "devices/"+clientMAC, "", c, h...); rec.Code != http.StatusNoContent {
		t.Errorf("remove: status %d", rec.Code)
	}
	apiErrorOf(t, ta.apiDo("DELETE", "devices/"+clientMAC, "", c, h...), http.StatusNotFound, "no_such_device")
}

// checkedBoxes approves the waiting box and a second box of its model, and
// keeps a playback check of the first (D70).
func (ta *testAdmin) checkedBoxes() (box, other store.Device) {
	ta.t.Helper()
	ctx := context.Background()
	ta.waitingDevices()
	box, err := ta.st.ApprovePairing(ctx, boxCode, householdAccount, "Living room", ta.clock)
	if err != nil {
		ta.t.Fatal(err)
	}
	other, err = ta.st.SeeDevice(ctx, "00:1A:79:00:00:03", "MAG322", ta.clock)
	if err != nil {
		ta.t.Fatal(err)
	}
	if other, err = ta.st.ApproveDevice(ctx, other.MAC, householdAccount, "Bedroom"); err != nil {
		ta.t.Fatal(err)
	}
	if err := ta.st.SetPlaybackCheck(ctx, store.PlaybackCheck{DeviceID: box.ID, Model: "MAG322", Firmware: "2.20.16-322",
		Findings: map[string]bool{"audio:dts": false, "audio:eac3": true, "format:matroska": true}, CheckedAt: ta.clock.Add(-2 * time.Hour)}); err != nil {
		ta.t.Fatal(err)
	}
	return box, other
}

func TestADeviceShowsItsCheck(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	box, other := ta.checkedBoxes()

	forget := `action="/admin/devices/` + boxMAC + `/forget-check"`
	mustContain(t, "the box that was checked", ta.do("GET", "/admin/devices/"+boxMAC+"/panel", nil, c).Body.String(),
		`<span class="note">checked 2 hours ago</span>`, `<span class="check-label">Plays</span> MKV, Dolby Digital Plus</p>`,
		`<span class="check-label">Does not play</span> DTS</p>`, forget)
	// Another box of its model plays by the same check, and cannot forget it.
	body := ta.do("GET", "/admin/devices/"+other.MAC+"/panel", nil, c).Body.String()
	mustContain(t, "another box of its model", body, `<span class="note">as Living room, of the same model</span>`, "MKV, Dolby Digital Plus")
	mustNotContain(t, "another box of its model", body, "/forget-check")

	hx := []string{"HX-Request", "true"}
	open := "/admin/accounts/1?device=" + url.QueryEscape(boxMAC)
	rec := ta.do("POST", "/admin/devices/"+boxMAC+"/forget-check", url.Values{"csrf": {csrf}, "back": {open}}, c, hx...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Forgot what the playback check of Living room ("+boxMAC+") found.") {
		t.Errorf("forget: status %d", rec.Code)
	}
	if _, err := ta.st.PlaybackCheck(context.Background(), box.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the check survived: %v", err)
	}
	mustContain(t, "the box after", rec.Body.String(), `<span class="note">not checked</span>`)
	mustNotContain(t, "the box after", rec.Body.String(), "checked 2 hours ago")
	rec = ta.do("POST", "/admin/devices/"+boxMAC+"/forget-check", url.Values{"csrf": {csrf}, "back": {open}}, c, hx...)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "has not been checked") {
		t.Errorf("forgetting again: status %d", rec.Code)
	}
}

func TestDevicesAPIChecks(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	ta.checkedBoxes()
	h := []string{csrfHeader, csrf}

	rec := ta.apiDo("GET", "devices", "", c)
	var list struct{ Devices []apiDevice }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d, %s", rec.Code, rec.Body)
	}
	found := 0
	for _, d := range list.Devices {
		if d.PlaybackCheck == nil {
			continue
		}
		found++
		pc := d.PlaybackCheck
		if d.MAC != boxMAC || pc.Firmware != "2.20.16-322" || !pc.CheckedAt.Equal(ta.clock.Add(-2*time.Hour)) ||
			strings.Join(pc.Plays, ", ") != "MKV, Dolby Digital Plus" || strings.Join(pc.DoesNotPlay, ", ") != "DTS" {
			t.Errorf("check %+v of %s", pc, d.MAC)
		}
	}
	if found != 1 || !strings.Contains(rec.Body.String(), `"playback_check": null`) {
		t.Errorf("%d checks: %s", found, rec.Body)
	}
	rec = ta.apiDo("PATCH", "devices/"+boxMAC, `{"label": "Lounge"}`, c, h...)
	var d apiDevice
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || d.PlaybackCheck == nil {
		t.Errorf("a changed device without its check: %s", rec.Body)
	}

	if rec = ta.apiDo("DELETE", "devices/"+boxMAC+"/playback-check", "", c, h...); rec.Code != http.StatusNoContent {
		t.Errorf("forget: status %d, %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("DELETE", "devices/"+boxMAC+"/playback-check", "", c, h...), http.StatusNotFound, "no_check")
	apiErrorOf(t, ta.apiDo("DELETE", "devices/00:1A:79:00:00:77/playback-check", "", c, h...), http.StatusNotFound, "no_such_device")
	apiErrorOf(t, ta.apiDo("DELETE", "devices/"+boxMAC+"/playback-check", "", c), http.StatusForbidden, "csrf")
}

// deviceStopper is a hub that records which boxes the admin stops, and why.
type deviceStopper struct {
	fakeStreams
	stopped []string // each call: the device's ID and the reason
}

func (s *deviceStopper) StopDevice(id int64, reason string) int {
	s.stopped = append(s.stopped, fmt.Sprintf("%d: %s", id, reason))
	return 1
}

// What a box plays stops when the administrator blocks, unpairs or removes
// it, or moves it to another account.
func TestDevicesThatAreTakenAwayStopPlaying(t *testing.T) {
	ta := newTestAdmin(t)
	stopper := &deviceStopper{}
	ta.UseStreams(stopper)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	h := []string{csrfHeader, csrf}
	ctx := context.Background()
	sam, err := ta.st.AddAccount(ctx, "Sam")
	if err != nil {
		t.Fatal(err)
	}
	approve := func(mac string) store.Device {
		t.Helper()
		d, err := ta.st.ApproveDevice(ctx, mac, store.HouseholdAccount, "")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	blocked, removed, moved := approve("00:1A:79:00:00:11"), approve("00:1A:79:00:00:12"), approve("00:1A:79:00:00:13")
	if rec := ta.apiDo("PATCH", "devices/"+moved.MAC, fmt.Sprintf(`{"account_id": %d}`, store.HouseholdAccount), c, h...); rec.Code != http.StatusOK {
		t.Fatalf("a move to the account that it has: status %d, %s", rec.Code, rec.Body)
	}
	if len(stopper.stopped) != 0 {
		t.Errorf("a box that stays where it is was stopped: %v", stopper.stopped)
	}

	if rec := ta.apiDo("POST", "devices/"+blocked.MAC+"/block", "", c, h...); rec.Code != http.StatusOK {
		t.Fatalf("block: status %d, %s", rec.Code, rec.Body)
	}
	if rec := ta.apiDo("DELETE", "devices/"+removed.MAC, "", c, h...); rec.Code != http.StatusNoContent {
		t.Fatalf("remove: status %d, %s", rec.Code, rec.Body)
	}
	if rec := ta.apiDo("PATCH", "devices/"+moved.MAC, fmt.Sprintf(`{"account_id": %d}`, sam.ID), c, h...); rec.Code != http.StatusOK {
		t.Fatalf("move: status %d, %s", rec.Code, rec.Body)
	}
	// A box that waits with a code and is paired is unpaired.
	if _, err := ta.st.RequestPairing(ctx, boxMAC, "MAG322", boxCode, store.HashSecret("box secret"), ta.clock); err != nil {
		t.Fatal(err)
	}
	paired, err := ta.approveCode(ctx, boxCode, store.HouseholdAccount, "Den")
	if err != nil {
		t.Fatal(err)
	}
	if rec := ta.apiDo("POST", "devices/"+boxMAC+"/unpair", "", c, h...); rec.Code != http.StatusOK {
		t.Fatalf("unpair: status %d, %s", rec.Code, rec.Body)
	}
	// A device that is not known stops nothing.
	ta.apiDo("DELETE", "devices/00:1A:79:00:00:77", "", c, h...)

	want := []string{
		fmt.Sprintf("%d: the device was blocked", blocked.ID),
		fmt.Sprintf("%d: the device was removed", removed.ID),
		fmt.Sprintf("%d: the device moved to another account", moved.ID),
		fmt.Sprintf("%d: the device was unpaired", paired.ID),
	}
	if !slices.Equal(stopper.stopped, want) {
		t.Errorf("the admin stopped %q, want %q", stopper.stopped, want)
	}
}
