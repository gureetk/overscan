// SPDX-License-Identifier: AGPL-3.0-or-later

package device

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"overscan.gureet.ca/internal/admin"
)

// A PIN counts from before it is checked, so PINs sent at once cannot all
// be checked: those that are being checked count as wrong until they turn
// out right.
func TestPINGuardCountsATryBeforeItIsChecked(t *testing.T) {
	var g pinGuard
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var tries []*pinTry
	for i := range pinTries {
		try, wait := g.begin(7, now)
		if try == nil {
			t.Fatalf("try %d waits %v", i, wait)
		}
		tries = append(tries, try)
	}
	if try, wait := g.begin(7, now); try != nil || wait != pinCheckingWait {
		t.Errorf("a try while %d are being checked: %v, wait %v, want none and %v", pinTries, try, wait, pinCheckingWait)
	}
	if w := g.wait(7, now); w != 0 {
		t.Errorf("by the wrong PINs on record alone, the box waits %v", w)
	}
	if try, wait := g.begin(8, now); try == nil {
		t.Errorf("another box waits %v", wait)
	} else {
		try.drop()
	}

	// One that could not be checked counts for nothing, and a right one
	// forgets the box's wrong ones.
	tries[0].drop()
	tries[0].drop() // told twice
	tries[1].wrong(now)
	tries[1].right() // told twice
	if got := len(g.failures[7]); got != 1 {
		t.Errorf("after one wrong PIN: %d on record", got)
	}
	try, wait := g.begin(7, now)
	if try == nil {
		t.Fatalf("after one try was dropped: wait %v", wait)
	}
	try.right()
	if got, checking := len(g.failures[7]), g.checking[7]; got != 0 || checking != 3 {
		t.Errorf("after a right PIN: %d wrong ones on record and %d being checked, want 0 and 3", got, checking)
	}

	// Wrong ones stay: the box waits as it does after five wrong PINs one
	// after another.
	for _, try := range tries[2:] {
		try.wrong(now)
	}
	for range 2 {
		try, wait := g.begin(7, now)
		if try == nil {
			t.Fatalf("with three wrong PINs: wait %v", wait)
		}
		try.wrong(now)
	}
	if try, wait := g.begin(7, now); try != nil || wait != pinLockout {
		t.Errorf("after %d wrong PINs: %v, wait %v, want none and %v", pinTries, try, wait, pinLockout)
	}
	if len(g.checking) != 0 {
		t.Errorf("tries still counted as being checked: %v", g.checking)
	}

	// A box that has waited gets one try at a time, and waits again
	// after a wrong one.
	now = now.Add(pinLockout)
	try, wait = g.begin(7, now)
	if try == nil {
		t.Fatalf("after the wait: wait %v", wait)
	}
	if try, wait := g.begin(7, now); try != nil || wait != pinCheckingWait {
		t.Errorf("a second try after the wait, while the first is being checked: %v, wait %v", try, wait)
	}
	try.wrong(now)
	if try, wait := g.begin(7, now); try != nil || wait != pinLockout {
		t.Errorf("after a wrong PIN that followed the wait: %v, wait %v, want none and %v", try, wait, pinLockout)
	}
}

// Wrong PINs that a box sends at once are counted before they are checked:
// five are checked, and the others are refused as after five wrong PINs.
func TestPINsSentAtOnceAreSlowedDown(t *testing.T) {
	h := newHarness(t)
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	// A PIN whose check takes a moment, as a real one's does, so that the
	// tries are all under way before the first is checked.
	hash, err := admin.HashPassword(ctx, "2468", admin.Params{Memory: 4 * 1024, Time: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetAccountPIN(ctx, 1, hash); err != nil {
		t.Fatal(err)
	}
	const sent = 30
	start := make(chan struct{})
	answers := make(chan string, sent)
	for i := range sent {
		go func() {
			<-start
			req, err := http.NewRequest(http.MethodPost, h.front.URL+Prefix+"pin", strings.NewReader(fmt.Sprintf(`{"pin":"%04d"}`, 1000+i)))
			if err != nil {
				answers <- err.Error()
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				answers <- err.Error()
				return
			}
			defer resp.Body.Close()
			var e struct{ Error string }
			_ = json.NewDecoder(resp.Body).Decode(&e)
			answers <- fmt.Sprintf("%d %s", resp.StatusCode, e.Error)
		}()
	}
	close(start)
	got := map[string]int{}
	for range sent {
		got[<-answers]++
	}
	if got["403 pin_wrong"] != pinTries || got["429 pin_locked"] != sent-pinTries {
		t.Errorf("%d wrong PINs sent at once were answered %v, want %d checked and %d refused", sent, got, pinTries, sent-pinTries)
	}
	var e struct{ Error string }
	if code := h.call("POST", Prefix+"pin", token, `{"pin":"2468"}`, &e); code != http.StatusTooManyRequests || e.Error != "pin_locked" {
		t.Errorf("the right PIN, after five wrong ones: %d %s", code, e.Error)
	}
}

// sharedChecks sends the same PIN for one box from several requests at
// once, with a check that holds until all the others wait for it, and
// returns how many said right, wrong, wait and failed, and how often the
// PIN was checked. first says what the first check finds.
func sharedChecks(t *testing.T, g *pinGuard, requests int, now time.Time, first func() (bool, error), later func() (bool, error)) (right, wrong, waits, failed, checked int) {
	t.Helper()
	var waiting atomic.Int32
	g.waiting = func() { waiting.Add(1) }
	defer func() { g.waiting = nil }()
	var calls atomic.Int32
	verify := func() (bool, error) {
		if calls.Add(1) > 1 {
			return later()
		}
		// The first check holds until every other request waits for it.
		deadline := time.Now().Add(10 * time.Second)
		for waiting.Load() < int32(requests-1) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		return first()
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, wait, err := g.check(context.Background(), 7, "hash", "2468", func() time.Time { return now }, verify)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				failed++
			case wait > 0:
				waits++
			case ok:
				right++
			default:
				wrong++
			}
		}()
	}
	wg.Wait()
	return right, wrong, waits, failed, int(calls.Load())
}

// A box sends the PIN that it keeps with each request for something
// locked, several at once when its viewer steps through channels. They
// share one check and are one try: none is told to wait, a wrong PIN
// counts once, and a check that could not be made is made again.
func TestPINSentAtOnceIsCheckedOnce(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	yes := func() (bool, error) { return true, nil }
	no := func() (bool, error) { return false, nil }
	const requests = 12

	var g pinGuard
	right, wrong, waits, failed, checked := sharedChecks(t, &g, requests, now, yes, yes)
	if right != requests || wrong+waits+failed != 0 || checked != 1 {
		t.Errorf("%d requests with the right PIN: %d right, %d wrong, %d told to wait, %d failed, %d checks; want all right from one check",
			requests, right, wrong, waits, failed, checked)
	}
	if len(g.failures) != 0 || len(g.checking) != 0 || len(g.checks) != 0 {
		t.Errorf("after a right PIN: failures %v, being checked %v, checks %d", g.failures, g.checking, len(g.checks))
	}

	right, wrong, waits, failed, checked = sharedChecks(t, &g, requests, now, no, no)
	if wrong != requests || right+waits+failed != 0 || checked != 1 {
		t.Errorf("%d requests with a wrong PIN: %d right, %d wrong, %d told to wait, %d failed, %d checks; want all wrong from one check",
			requests, right, wrong, waits, failed, checked)
	}
	if got := len(g.failures[7]); got != 1 || len(g.checking) != 0 {
		t.Errorf("after a wrong PIN sent %d times at once: %d wrong PINs on record, being checked %v; want 1 and none", requests, got, g.checking)
	}

	// The first check is not made, as when its request went away: the
	// others do not take it for an answer.
	g = pinGuard{}
	gone := func() (bool, error) { return false, context.Canceled }
	right, wrong, waits, failed, checked = sharedChecks(t, &g, requests, now, gone, yes)
	if failed != 1 || right != requests-1 || wrong+waits != 0 || checked < 2 {
		t.Errorf("a check that was not made: %d right, %d wrong, %d told to wait, %d failed, %d checks; want one failed and the others right from a check of their own",
			right, wrong, waits, failed, checked)
	}
	if len(g.failures) != 0 || len(g.checking) != 0 || len(g.checks) != 0 {
		t.Errorf("after a check that was not made: failures %v, being checked %v, checks %d", g.failures, g.checking, len(g.checks))
	}

	// A check that panics leaves no request waiting and no try counted.
	g = pinGuard{}
	func() {
		defer func() { _ = recover() }()
		_, _, _ = g.check(context.Background(), 7, "hash", "2468", func() time.Time { return now }, func() (bool, error) { panic("a check that breaks") })
	}()
	if len(g.checking) != 0 || len(g.checks) != 0 {
		t.Errorf("after a check that panicked: being checked %v, checks %d", g.checking, len(g.checks))
	}

	// Different PINs are different tries, as before.
	g = pinGuard{}
	for i := range pinTries {
		if ok, wait, err := g.check(context.Background(), 7, "hash", fmt.Sprint(1000+i), func() time.Time { return now }, no); ok || wait != 0 || err != nil {
			t.Fatalf("wrong PIN %d: %v, %v, %v", i, ok, wait, err)
		}
	}
	if ok, wait, err := g.check(context.Background(), 7, "hash", "2468", func() time.Time { return now }, yes); ok || wait != pinLockout || err != nil {
		t.Errorf("after %d wrong PINs: %v, wait %v, %v; want a wait of %v", pinTries, ok, wait, err, pinLockout)
	}
}

// The right PIN, sent by a box with several requests at once, plays all of
// them.
func TestRightPINsSentAtOnceAllPlay(t *testing.T) {
	h := newHarness(t)
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	hash, err := admin.HashPassword(ctx, "2468", admin.Params{Memory: 4 * 1024, Time: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetAccountPIN(ctx, 1, hash); err != nil {
		t.Fatal(err)
	}
	const sent = 12
	start := make(chan struct{})
	answers := make(chan string, sent)
	for range sent {
		go func() {
			<-start
			req, err := http.NewRequest(http.MethodPost, h.front.URL+Prefix+"pin", strings.NewReader(`{"pin":"2468"}`))
			if err != nil {
				answers <- err.Error()
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				answers <- err.Error()
				return
			}
			defer resp.Body.Close()
			var e struct{ Error string }
			_ = json.NewDecoder(resp.Body).Decode(&e)
			answers <- fmt.Sprintf("%d %s", resp.StatusCode, e.Error)
		}()
	}
	close(start)
	got := map[string]int{}
	for range sent {
		got[<-answers]++
	}
	if got["200 "] != sent {
		t.Errorf("%d requests with the right PIN, sent at once, were answered %v; want all 200", sent, got)
	}
}
