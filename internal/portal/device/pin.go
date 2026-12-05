// SPDX-License-Identifier: AGPL-3.0-or-later

package device

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"
)

// The parental PIN (D55): a box gets five tries, and after a fifth wrong PIN
// within a quarter of an hour it waits five minutes. A try counts from
// before it is checked, which takes a moment, so that tries sent at once
// meet one another's count.
const (
	pinTries   = 5
	pinWindow  = 15 * time.Minute
	pinLockout = 5 * time.Minute

	// pinCheckingWait is how long a box is told to wait when it is
	// refused for its tries that are still being checked.
	pinCheckingWait = 2 * time.Second
)

// pinGuard counts each box's wrong PINs.
type pinGuard struct {
	mu       sync.Mutex
	failures map[int64][]time.Time // by device
	checking map[int64]int         // tries that are being checked, by device
	checks   map[pinKey]*pinCheck  // the checks that are being made
	waiting  func()                // called by a request that waits for another's check, in tests
}

// pinKey names a check: a device, and a PIN with the hash that it is
// checked against, digested so that no PIN is kept as a key.
type pinKey struct {
	deviceID int64
	sum      [sha256.Size]byte
}

// pinCheck is one check of a PIN, which a box's requests that carry the
// same PIN share. done closes once it is over; made says whether it was
// made at all, and right what it found.
type pinCheck struct {
	done  chan struct{}
	made  bool
	right bool
}

// recent returns a device's wrong PINs within the window before now.
func (g *pinGuard) recent(deviceID int64, now time.Time) []time.Time {
	var out []time.Time
	for _, at := range g.failures[deviceID] {
		if now.Sub(at) < pinWindow {
			out = append(out, at)
		}
	}
	return out
}

// wait returns how long a device must wait before it may try a PIN, 0 if it
// may now, by the wrong PINs on record. A PIN that is to be checked goes
// through begin, which also counts it.
func (g *pinGuard) wait(deviceID int64, now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.waitFor(deviceID, now)
}

// waitFor is wait, for a caller that holds g.mu.
func (g *pinGuard) waitFor(deviceID int64, now time.Time) time.Duration {
	recent := g.recent(deviceID, now)
	if len(recent) < pinTries {
		return 0
	}
	return max(0, recent[len(recent)-1].Add(pinLockout).Sub(now))
}

// pinTry is a PIN that is being checked. Its outcome is told once, with
// right, wrong or drop; a second telling does nothing.
type pinTry struct {
	g        *pinGuard
	deviceID int64
	done     bool // g.mu
}

// begin looks and counts in one step. It returns how long a device must
// wait before it may try a PIN; or, when it need not wait, it counts the
// try as one that is being checked and returns it, for its outcome to be
// told. A device waits for its wrong PINs on record as wait says, and for
// a moment when those together with its tries still being checked make
// five. A device that has waited after five wrong PINs gets one try at a
// time.
func (g *pinGuard) begin(deviceID int64, now time.Time) (*pinTry, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.beginLocked(deviceID, now)
}

// beginLocked is begin, for a caller that holds g.mu.
func (g *pinGuard) beginLocked(deviceID int64, now time.Time) (*pinTry, time.Duration) {
	if d := g.waitFor(deviceID, now); d > 0 {
		return nil, d
	}
	if g.checking[deviceID] >= max(1, pinTries-len(g.recent(deviceID, now))) {
		return nil, pinCheckingWait
	}
	if g.checking == nil {
		g.checking = map[int64]int{}
	}
	g.checking[deviceID]++
	return &pinTry{g: g, deviceID: deviceID}, 0
}

// end takes t out of the tries that are being checked, and reports whether
// its outcome had not been told yet. It needs g.mu.
func (t *pinTry) end() bool {
	if t.done {
		return false
	}
	t.done = true
	g := t.g
	if g.checking[t.deviceID]--; g.checking[t.deviceID] <= 0 {
		delete(g.checking, t.deviceID)
	}
	return true
}

// right tells that the PIN was right: the device's wrong PINs are
// forgotten.
func (t *pinTry) right() {
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	if t.end() {
		delete(t.g.failures, t.deviceID)
	}
}

// wrong tells that the PIN was wrong, which is recorded.
func (t *pinTry) wrong(now time.Time) {
	g := t.g
	g.mu.Lock()
	defer g.mu.Unlock()
	if !t.end() {
		return
	}
	if g.failures == nil {
		g.failures = map[int64][]time.Time{}
	}
	g.failures[t.deviceID] = append(g.recent(t.deviceID, now), now)
}

// drop tells that the PIN could not be checked: it counts for nothing.
func (t *pinTry) drop() {
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	t.end()
}

// check checks the PIN that a device gives against hash, with verify,
// which takes a moment. It returns whether the PIN is right; or how long
// the device must wait before it may try one; or verify's error, or ctx's
// when the request went away while it waited.
//
// The try counts from before it is checked, as begin says. A PIN that is
// being checked for the device already is not checked twice: the requests
// that carry it wait for the one check, and are the one try. A box keeps a
// right PIN and sends it with every request for something locked, several
// at once when its viewer steps through channels, and those are not
// guesses.
func (g *pinGuard) check(ctx context.Context, deviceID int64, hash, pin string, now func() time.Time, verify func() (bool, error)) (right bool, wait time.Duration, err error) {
	key := pinKey{deviceID, sha256.Sum256([]byte(hash + "\x00" + pin))}
	for {
		g.mu.Lock()
		other := g.checks[key]
		if other == nil {
			try, wait := g.beginLocked(deviceID, now())
			if try == nil {
				g.mu.Unlock()
				return false, wait, nil
			}
			c := &pinCheck{done: make(chan struct{})}
			if g.checks == nil {
				g.checks = map[pinKey]*pinCheck{}
			}
			g.checks[key] = c
			g.mu.Unlock()
			return g.lead(key, c, try, now, verify)
		}
		g.mu.Unlock()
		if g.waiting != nil {
			g.waiting()
		}
		select {
		case <-other.done:
		case <-ctx.Done():
			return false, 0, ctx.Err()
		}
		if other.made {
			return other.right, 0, nil
		}
		// The check that this request waited for was not made, as when
		// its request went away: it looks again, and makes its own.
	}
}

// lead makes the check c, which is counted as try, and tells its outcome
// to try and then to the requests that wait for c.
func (g *pinGuard) lead(key pinKey, c *pinCheck, try *pinTry, now func() time.Time, verify func() (bool, error)) (bool, time.Duration, error) {
	defer func() {
		// Whatever happened, verify's panic included, no request goes
		// on waiting, and a try whose outcome was not told counts for
		// nothing.
		try.drop()
		g.mu.Lock()
		delete(g.checks, key)
		g.mu.Unlock()
		close(c.done)
	}()
	right, err := verify()
	if err != nil {
		return false, 0, err
	}
	if right {
		try.right()
	} else {
		try.wrong(now())
	}
	c.made, c.right = true, right
	return right, 0, nil
}
