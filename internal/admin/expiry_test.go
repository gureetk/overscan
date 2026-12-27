// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// expiresAt returns when the household's account ends.
func (ta *testAdmin) expiresAt() time.Time {
	ta.t.Helper()
	acct, err := ta.st.Account(context.Background(), householdAccount)
	if err != nil {
		ta.t.Fatal(err)
	}
	return acct.ExpiresAt
}

// Home says that the household's account has ended, and leads to where its
// end date is set, with every other account's.
func TestHomeSaysThatTheHouseholdHasEnded(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")

	// The account plays until the end of the day chosen, in the server's
	// time zone.
	rec := ta.do("POST", "/admin/accounts/1/expiry", url.Values{"csrf": {csrf}, "date": {"2027-12-31"}}, c)
	if got, want := ta.expiresAt(), time.Date(2028, 1, 1, 0, 0, 0, 0, time.Local); !got.Equal(want) {
		t.Errorf("status %d: ends at %v, want %v", rec.Code, got, want)
	}
	if home := ta.do("GET", "/admin/", nil, c).Body.String(); strings.Contains(home, "account has ended") {
		t.Error("Home says the account ended before its end date")
	}
	// A day that has passed ends the account at once.
	ta.do("POST", "/admin/accounts/1/expiry", url.Values{"csrf": {csrf}, "date": {"2026-11-01"}}, c)
	mustContain(t, "Home", ta.do("GET", "/admin/", nil, c).Body.String(), "The household&#39;s account has ended",
		"Its end date was 1 November 2026.", `href="/admin/accounts/1"`)
	mustContain(t, "where it is set", ta.do("GET", "/admin/accounts/1", nil, c).Body.String(), `id="end-more"`,
		"The end date was 1 November 2026: the devices and TV apps play nothing.", `<span class="aside bad">Ended</span>`)
}

func TestExpiryAPI(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	h := []string{csrfHeader, csrf}
	read := func(rec interface{ Result() *http.Response }) (apiExpiry, int) {
		t.Helper()
		res := rec.Result()
		var body apiExpiry
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatalf("status %d: %v", res.StatusCode, err)
		}
		return body, res.StatusCode
	}

	if got, status := read(ta.apiDo("GET", "expiry", "", c)); status != http.StatusOK || got.ExpiresAt != nil || got.Ended {
		t.Errorf("at first: %+v, status %d", got, status)
	}
	got, status := read(ta.apiDo("PUT", "expiry", `{"expires_at": "2028-01-01T00:00:00Z"}`, c, h...))
	if status != http.StatusOK || got.ExpiresAt == nil || !got.ExpiresAt.Equal(time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)) || got.Ended {
		t.Errorf("set: %+v, status %d", got, status)
	}
	if got, _ = read(ta.apiDo("PUT", "expiry", `{"expires_at": "2026-11-13T10:00:00Z"}`, c, h...)); !got.Ended {
		t.Errorf("a time that has come: %+v", got)
	}
	for _, body := range []string{`{"expires_at": null}`, `{"expires_at": "2028-01-01"}`, `{"expires_at": 1800000000}`, `{}`} {
		apiErrorOf(t, ta.apiDo("PUT", "expiry", body, c, h...), http.StatusBadRequest, "bad_date")
	}
	apiErrorOf(t, ta.apiDo("PUT", "expiry", `{"expires_at": "2028-01-01T00:00:00Z"}`, c), http.StatusForbidden, "csrf")
	if got, status = read(ta.apiDo("DELETE", "expiry", "", c, h...)); status != http.StatusOK || got.ExpiresAt != nil || got.Ended || !ta.expiresAt().IsZero() {
		t.Errorf("remove: %+v, status %d", got, status)
	}
}
