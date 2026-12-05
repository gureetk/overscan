// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// holdChecks keeps the one queue that checks passwords busy until the
// function that it returns is called, so that the tries sent meanwhile are
// all under way at once.
func holdChecks(t *testing.T) (release func()) {
	t.Helper()
	hashing <- struct{}{}
	release = sync.OnceFunc(func() { <-hashing })
	t.Cleanup(release)
	return release
}

// refusedAtOnce reads the outcomes of tries that were sent together while
// the checks are held, and returns once all but few of them were refused,
// which refused tells of an outcome. The few are being checked, and wait.
func refusedAtOnce[T any](t *testing.T, release func(), outcomes <-chan T, sent, few int, refused func(T) bool) {
	t.Helper()
	for n := 0; n < sent-few; n++ {
		select {
		case o := <-outcomes:
			if !refused(o) {
				release()
				t.Fatalf("a try of %d sent at once was answered %v before any was checked", sent, o)
			}
		case <-time.After(10 * time.Second):
			release()
			t.Fatalf("of %d tries sent at once, %d were refused before any was checked, want %d", sent, n, sent-few)
		}
	}
}

// signInFrom tries to sign in from addr.
func (ta *testAdmin) signInFrom(addr, password string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/admin/sign-in",
		strings.NewReader(url.Values{"username": {"admin"}, "password": {password}}.Encode()))
	r.RemoteAddr = addr + ":40000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ta.handler.ServeHTTP(rec, r)
	return rec
}

// Wrong sign-ins sent at once are counted before they are checked: five
// are checked and the others refused at once, without a wait in the queue
// that checks passwords and PINs, and another address still signs in.
func TestSignInsSentAtOnceAreSlowedDown(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	release := holdChecks(t)
	const sent = 40
	codes := make(chan int, sent)
	for range sent {
		go func() { codes <- ta.signInFrom("192.0.2.10", "wrong horse").Code }()
	}
	refusedAtOnce(t, release, codes, sent, maxFailures, func(code int) bool { return code == http.StatusTooManyRequests })
	// A try that is refused while others are being checked is not told
	// that sign-ins failed: none has, yet.
	if rec := ta.signInFrom("192.0.2.10", "wrong horse"); rec.Code != http.StatusTooManyRequests ||
		!strings.Contains(rec.Body.String(), "Too many sign-ins at once. Try again in a moment.") || strings.Contains(rec.Body.String(), "failed") {
		t.Errorf("a sign-in while five are being checked: status %d, %q", rec.Code, between(rec.Body.String(), "Too many", "."))
	}
	other := make(chan int, 1)
	go func() { other <- ta.signInFrom("192.0.2.11", "correct horse").Code }()
	release()
	for range maxFailures {
		if code := <-codes; code != http.StatusUnauthorized {
			t.Errorf("a wrong sign-in that was checked: status %d", code)
		}
	}
	if code := <-other; code != http.StatusSeeOther {
		t.Errorf("a right sign-in from another address, meanwhile: status %d", code)
	}
	rec := ta.signInFrom("192.0.2.10", "correct horse")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "900" ||
		!strings.Contains(rec.Body.String(), "Too many failed sign-ins. Try again in 15 minutes.") {
		t.Errorf("the address, after its five wrong sign-ins: status %d, Retry-After %q, %q", rec.Code, rec.Header().Get("Retry-After"),
			between(rec.Body.String(), "Too many", "."))
	}
}

// between returns the part of s from the first from to the next to, for a
// test's message.
func between(s, from, to string) string {
	i := strings.Index(s, from)
	if i < 0 {
		return ""
	}
	if j := strings.Index(s[i:], to); j >= 0 {
		return s[i : i+j+len(to)]
	}
	return s[i:]
}

// So are wrong current passwords, where the password is changed.
func TestPasswordChangesSentAtOnceAreSlowedDown(t *testing.T) {
	ta := newTestAdmin(t)
	ta.setPassword("correct horse")
	c, csrf := ta.signIn("correct horse")
	release := holdChecks(t)
	const sent = 20
	codes := make(chan int, sent)
	for range sent {
		go func() {
			codes <- ta.do("POST", "/admin/password", url.Values{"csrf": {csrf}, "current": {"wrong horse"},
				"new": {"battery staple"}, "again": {"battery staple"}}, c).Code
		}()
	}
	refusedAtOnce(t, release, codes, sent, maxFailures, func(code int) bool { return code == http.StatusTooManyRequests })
	release()
	for range maxFailures {
		if code := <-codes; code != http.StatusBadRequest {
			t.Errorf("a wrong current password that was checked: status %d", code)
		}
	}
	rec := ta.do("POST", "/admin/password", url.Values{"csrf": {csrf}, "current": {"correct horse"},
		"new": {"battery staple"}, "again": {"battery staple"}}, c)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("the right current password, after five wrong ones: status %d", rec.Code)
	}
	u, _ := ta.st.AdminUser(context.Background())
	if ok, _ := CheckPassword(context.Background(), u.PasswordHash, "correct horse"); !ok {
		t.Error("the password was changed")
	}
}

// testLogins returns a checker of logins with a clock that stands still,
// and the account "alex" with the password "correct-horse".
func testLogins(t *testing.T) *Logins {
	t.Helper()
	ta := newTestAdmin(t)
	ctx := context.Background()
	l := NewLogins(ta.st)
	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return clock }
	hash, err := HashPassword(ctx, "correct-horse", cheap)
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.st.SetAccountLogin(ctx, householdAccount, "alex", hash); err != nil {
		t.Fatal(err)
	}
	return l
}

// Wrong logins sent at once are counted before they are checked, those
// with a username that no account has among them.
func TestLoginsSentAtOnceAreSlowedDown(t *testing.T) {
	l := testLogins(t)
	ctx := context.Background()
	const addr = "192.0.2.20"
	release := holdChecks(t)
	const sent = 40
	errs := make(chan error, sent)
	for i := range sent {
		go func() {
			username := "alex"
			if i%2 == 1 {
				username = "nobody"
			}
			_, err := l.Check(ctx, username, fmt.Sprintf("wrong-horse-%d", i), addr)
			errs <- err
		}()
	}
	refusedAtOnce(t, release, errs, sent, maxFailures, func(err error) bool {
		// Refused for coming at once, and told so: none was wrong yet.
		var wait *LoginWait
		return errors.As(err, &wait) && wait.For > 0 && wait.AtOnce && strings.Contains(err.Error(), "at once")
	})
	other := make(chan error, 1)
	go func() {
		_, err := l.Check(ctx, "alex", "correct-horse", "192.0.2.21")
		other <- err
	}()
	release()
	for range maxFailures {
		if err := <-errs; !errors.Is(err, ErrLogin) {
			t.Errorf("a wrong login that was checked: %v", err)
		}
	}
	if err := <-other; err != nil {
		t.Errorf("a right login from another address, meanwhile: %v", err)
	}
	var wait *LoginWait
	if _, err := l.Check(ctx, "alex", "correct-horse", addr); !errors.As(err, &wait) || wait.For < failWindow-time.Second || wait.AtOnce {
		t.Errorf("the address, after its five wrong logins: %v", err)
	}
}

// A player sends its login with each of the requests that it starts with.
// They share the one check, and count as the one try.
func TestALoginSentAtOnceIsCheckedOnce(t *testing.T) {
	l := testLogins(t)
	var waiting atomic.Int32
	l.waiting = func() { waiting.Add(1) }
	const addr = "192.0.2.20"
	for _, tc := range []struct {
		password string
		want     error
		failures int
	}{
		{"wrong-horse", ErrLogin, 1},
		{"correct-horse", nil, 0},
	} {
		release := holdChecks(t)
		const sent = 12
		waiting.Store(0)
		errs := make(chan error, sent)
		for range sent {
			go func() {
				_, err := l.Check(context.Background(), "alex", tc.password, addr)
				errs <- err
			}()
		}
		// One request checks the login, and the others wait for it.
		for deadline := time.Now().Add(10 * time.Second); waiting.Load() < sent-1; time.Sleep(time.Millisecond) {
			if len(errs) != 0 || time.Now().After(deadline) {
				release()
				t.Fatalf("of %d requests with the login %q, %d wait for the one check and %d were answered before it was made",
					sent, tc.password, waiting.Load(), len(errs))
			}
		}
		release()
		for range sent {
			if err := <-errs; !errors.Is(err, tc.want) {
				t.Errorf("a request with the login %q: %v, want %v", tc.password, err, tc.want)
			}
		}
		l.limit.mu.Lock()
		if got := len(l.limit.failures[addr]); got != tc.failures || l.limit.checkingAll != 0 {
			t.Errorf("after %d requests with the login %q: %d failures on record and %d tries being checked, want %d and 0",
				sent, tc.password, got, l.limit.checkingAll, tc.failures)
		}
		l.limit.mu.Unlock()
	}
}

// A request that waited for a check that was not made, since the request
// that made it went away, makes its own.
func TestALoginIsCheckedAgainWhenItsCheckWasNotMade(t *testing.T) {
	l := testLogins(t)
	var waiting atomic.Int32
	l.waiting = func() { waiting.Add(1) }
	const addr = "192.0.2.20"
	release := holdChecks(t)
	first, leave := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := l.Check(first, "alex", "correct-horse", addr)
		errs <- err
	}()
	for {
		l.limit.mu.Lock()
		checking := l.limit.checkingAll
		l.limit.mu.Unlock()
		if checking == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	second := make(chan error, 1)
	go func() {
		_, err := l.Check(context.Background(), "alex", "correct-horse", addr)
		second <- err
	}()
	for waiting.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	leave()
	if err := <-errs; !errors.Is(err, context.Canceled) {
		t.Errorf("the request that went away: %v", err)
	}
	release()
	if err := <-second; err != nil {
		t.Errorf("the request that waited for it: %v", err)
	}
	l.limit.mu.Lock()
	defer l.limit.mu.Unlock()
	if len(l.limit.failures[addr]) != 0 || l.limit.checkingAll != 0 {
		t.Errorf("%d failures on record and %d tries being checked, want none", len(l.limit.failures[addr]), l.limit.checkingAll)
	}
}
