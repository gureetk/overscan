// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"sync"
	"time"
)

// Failed sign-ins slow down further tries (D44). An address that has failed
// maxFailures times within failWindow waits until the oldest of those
// failures leaves the window. Failures from all addresses together are held
// to maxAllFailures in the window, against guessing from many addresses.
//
// A try counts from before it is checked: a check takes a few hundred
// milliseconds and waits its turn, and tries that arrive meanwhile must
// find it counted. So the tries that are being checked count as failures
// until they turn out right, and no more than maxChecking are checked at
// a time, so that a burst of them cannot keep the one queue that checks
// passwords and PINs for long.
const (
	failWindow     = 15 * time.Minute
	maxFailures    = 5
	maxAllFailures = 50
	maxAddresses   = 1024 // addresses remembered at once
	maxChecking    = 10   // tries that are being checked at once

	// checkingWait is how long a try is told to wait when it is refused
	// for the tries that are still being checked: they are done in a
	// moment, and then it meets their outcome.
	checkingWait = 2 * time.Second
)

// limiter counts failed sign-ins by address.
type limiter struct {
	mu          sync.Mutex
	failures    map[string][]time.Time // by address, oldest first, within the window
	all         []time.Time            // every address, oldest first, within the window
	checking    map[string]int         // tries that are being checked, by address
	checkingAll int                    // and from every address
}

func newLimiter() *limiter {
	return &limiter{failures: map[string][]time.Time{}, checking: map[string]int{}}
}

// wait returns how long addr must wait before it may try to sign in, or 0,
// by the failures on record. A try that is to be checked goes through
// begin, which also counts it.
func (l *limiter) wait(addr string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forget(now)
	return l.waitFor(addr, now)
}

// waitFor is wait, for a caller that holds l.mu and has forgotten what is
// old.
func (l *limiter) waitFor(addr string, now time.Time) time.Duration {
	var d time.Duration
	if fs := l.failures[addr]; len(fs) >= maxFailures {
		d = fs[len(fs)-maxFailures].Add(failWindow).Sub(now)
	}
	if len(l.all) >= maxAllFailures {
		d = max(d, l.all[len(l.all)-maxAllFailures].Add(failWindow).Sub(now))
	}
	return max(d, 0)
}

// try is a try to sign in that is being checked. Its outcome is told once,
// with right, wrong or drop; a second telling does nothing.
type try struct {
	l    *limiter
	addr string
	done bool // l.mu
}

// begin looks and counts in one step. It returns how long addr must wait
// before it may try to sign in; or, when it need not wait, it counts the
// try as one that is being checked and returns it, for its outcome to be
// told. A try waits for the failures on record as wait says, and for a
// moment when those together with the tries still being checked reach a
// limit; atOnce tells the second from the first, since nothing need have
// been wrong then.
func (l *limiter) begin(addr string, now time.Time) (t *try, wait time.Duration, atOnce bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forget(now)
	if d := l.waitFor(addr, now); d > 0 {
		return nil, d, false
	}
	if len(l.failures[addr])+l.checking[addr] >= maxFailures ||
		len(l.all)+l.checkingAll >= maxAllFailures || l.checkingAll >= maxChecking {
		return nil, checkingWait, true
	}
	l.checking[addr]++
	l.checkingAll++
	return &try{l: l, addr: addr}, 0, false
}

// end takes t out of the tries that are being checked, and reports whether
// its outcome had not been told yet. It needs l.mu.
func (t *try) end() bool {
	if t.done {
		return false
	}
	t.done = true
	l := t.l
	l.checkingAll--
	if l.checking[t.addr]--; l.checking[t.addr] <= 0 {
		delete(l.checking, t.addr)
	}
	return true
}

// right tells that t signed in: its address's failures are forgotten.
func (t *try) right() {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if t.end() {
		delete(t.l.failures, t.addr)
	}
}

// wrong tells that t failed, which is recorded.
func (t *try) wrong(now time.Time) {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	if t.end() {
		t.l.record(t.addr, now)
	}
}

// drop tells that t could not be checked, as when the store failed or its
// request went away: it counts for nothing.
func (t *try) drop() {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	t.end()
}

// record writes down a failed sign-in from addr. It needs l.mu.
func (l *limiter) record(addr string, now time.Time) {
	l.forget(now)
	if _, ok := l.failures[addr]; !ok && len(l.failures) >= maxAddresses {
		// Make room by forgetting the address whose last failure is oldest.
		var oldest string
		var at time.Time
		for a, fs := range l.failures {
			if last := fs[len(fs)-1]; oldest == "" || last.Before(at) {
				oldest, at = a, last
			}
		}
		delete(l.failures, oldest)
	}
	l.failures[addr] = append(l.failures[addr], now)
	l.all = append(l.all, now)
}

// forget drops failures older than the window.
func (l *limiter) forget(now time.Time) {
	cutoff := now.Add(-failWindow)
	for a, fs := range l.failures {
		i := 0
		for i < len(fs) && !fs[i].After(cutoff) {
			i++
		}
		if i == len(fs) {
			delete(l.failures, a)
		} else if i > 0 {
			l.failures[a] = fs[i:]
		}
	}
	i := 0
	for i < len(l.all) && !l.all[i].After(cutoff) {
		i++
	}
	l.all = l.all[i:]
}
