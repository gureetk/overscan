// SPDX-License-Identifier: AGPL-3.0-or-later

package device

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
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
