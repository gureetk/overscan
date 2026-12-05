// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"fmt"
	"testing"
	"time"
)

// fail records a failed sign-in from addr, as a try that was wrong does.
func (l *limiter) fail(addr string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.record(addr, now)
}

func TestLimiterSlowsAnAddress(t *testing.T) {
	l := newLimiter()
	start := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for i := range maxFailures {
		if w := l.wait("192.0.2.10", start); w != 0 {
			t.Fatalf("waits %v after %d failures", w, i)
		}
		l.fail("192.0.2.10", start.Add(time.Duration(i)*time.Minute))
	}
	now := start.Add(5 * time.Minute)
	if w := l.wait("192.0.2.10", now); w != 10*time.Minute {
		t.Errorf("after %d failures: wait %v, want 10m, until the first failure leaves the window", maxFailures, w)
	}
	if w := l.wait("192.0.2.11", now); w != 0 {
		t.Errorf("another address waits %v", w)
	}
	if w := l.wait("192.0.2.10", start.Add(failWindow).Add(time.Second)); w != 0 {
		t.Errorf("once the first failure has left the window: wait %v", w)
	}

	l.fail("192.0.2.12", now)
	try, wait, _ := l.begin("192.0.2.12", now)
	if try == nil {
		t.Fatalf("an address with one failure waits %v", wait)
	}
	try.right()
	if _, ok := l.failures["192.0.2.12"]; ok {
		t.Error("a sign-in did not forget the address's failures")
	}
}

// A try counts from before it is checked, so tries sent at once cannot
// all be checked: those that are being checked count as failures until
// they turn out right.
func TestLimiterCountsATryBeforeItIsChecked(t *testing.T) {
	l := newLimiter()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	const addr = "192.0.2.10"
	var tries []*try
	for i := range maxFailures {
		try, wait, _ := l.begin(addr, now)
		if try == nil {
			t.Fatalf("try %d waits %v", i, wait)
		}
		tries = append(tries, try)
	}
	if try, wait, atOnce := l.begin(addr, now); try != nil || wait != checkingWait || !atOnce {
		t.Errorf("a try while %d are being checked: %v, wait %v, at once %v; want none, %v and true", maxFailures, try, wait, atOnce, checkingWait)
	}
	if w := l.wait(addr, now); w != 0 {
		t.Errorf("by the failures on record alone, the address waits %v", w)
	}
	if try, wait, _ := l.begin("192.0.2.11", now); try == nil {
		t.Errorf("another address waits %v", wait)
	} else {
		try.drop()
	}

	// One that could not be checked counts for nothing, and one that
	// was right forgets the address's failures.
	tries[0].drop()
	tries[0].drop() // told twice
	tries[1].wrong(now)
	tries[1].right() // told twice
	if got := len(l.failures[addr]); got != 1 {
		t.Errorf("after one wrong try: %d failures on record", got)
	}
	try, wait, _ := l.begin(addr, now)
	if try == nil {
		t.Fatalf("after one try was dropped: wait %v", wait)
	}
	try.right()
	if got, checking := len(l.failures[addr]), l.checking[addr]; got != 0 || checking != 3 {
		t.Errorf("after a right try: %d failures on record and %d tries being checked, want 0 and 3", got, checking)
	}

	// Wrong ones stay: the address waits as it does after five failures
	// one after another.
	for _, try := range tries[2:] {
		try.wrong(now)
	}
	for range 2 {
		try, wait, _ := l.begin(addr, now)
		if try == nil {
			t.Fatalf("with three failures: wait %v", wait)
		}
		try.wrong(now)
	}
	if try, wait, atOnce := l.begin(addr, now); try != nil || wait != failWindow || atOnce {
		t.Errorf("after %d wrong tries: %v, wait %v, at once %v; want none, %v and false", maxFailures, try, wait, atOnce, failWindow)
	}
	if len(l.checking) != 0 || l.checkingAll != 0 {
		t.Errorf("tries still counted as being checked: %v, %d", l.checking, l.checkingAll)
	}
}

// Only a few tries are checked at a time, whatever their addresses, so
// that a burst from many addresses cannot fill the queue that checks
// passwords and PINs.
func TestLimiterChecksAFewAtATime(t *testing.T) {
	l := newLimiter()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var tries []*try
	for i := range maxChecking {
		try, wait, _ := l.begin(fmt.Sprintf("192.0.2.%d", i), now)
		if try == nil {
			t.Fatalf("try %d waits %v", i, wait)
		}
		tries = append(tries, try)
	}
	if try, wait, _ := l.begin("198.51.100.1", now); try != nil || wait != checkingWait {
		t.Errorf("a try while %d are being checked: %v, wait %v, want none and %v", maxChecking, try, wait, checkingWait)
	}
	tries[0].drop()
	if try, wait, _ := l.begin("198.51.100.1", now); try == nil {
		t.Errorf("once one is done, a try waits %v", wait)
	}
}

// The tries that are being checked count towards the limit of all
// addresses together.
func TestLimiterCountsTriesOfEveryone(t *testing.T) {
	l := newLimiter()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := range maxAllFailures - 1 {
		l.fail(fmt.Sprintf("192.0.2.%d", i), now)
	}
	try, wait, _ := l.begin("198.51.100.1", now)
	if try == nil {
		t.Fatalf("with %d failures in all: wait %v", maxAllFailures-1, wait)
	}
	if try, wait, _ := l.begin("198.51.100.2", now); try != nil || wait != checkingWait {
		t.Errorf("a try that would be the one past the limit of all: %v, wait %v", try, wait)
	}
	try.wrong(now)
	if try, wait, _ := l.begin("198.51.100.2", now); try != nil || wait != failWindow {
		t.Errorf("after %d failures in all: %v, wait %v, want none and %v", maxAllFailures, try, wait, failWindow)
	}
}

func TestLimiterSlowsEveryone(t *testing.T) {
	l := newLimiter()
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for i := range maxAllFailures {
		l.fail(fmt.Sprintf("192.0.2.%d", i%200), now)
	}
	if w := l.wait("198.51.100.1", now); w != failWindow {
		t.Errorf("after %d failures from many addresses, a new address waits %v, want %v", maxAllFailures, w, failWindow)
	}
}

func TestLimiterForgetsOldAddresses(t *testing.T) {
	l := newLimiter()
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for i := range maxAddresses + 10 {
		l.fail(fmt.Sprintf("addr-%d", i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(l.failures) != maxAddresses {
		t.Errorf("remembers %d addresses, want %d", len(l.failures), maxAddresses)
	}
	if _, ok := l.failures["addr-0"]; ok {
		t.Error("the address whose failure is oldest was kept")
	}
	if _, ok := l.failures[fmt.Sprintf("addr-%d", maxAddresses+9)]; !ok {
		t.Error("the newest address was dropped")
	}
}
