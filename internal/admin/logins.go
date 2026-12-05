// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Logins checks the logins and playlist tokens of accounts (D102), for the
// outputs that players other than the boxes use. Wrong ones are slowed down
// as the administrator's sign-in is (D44), with a count of their own, so
// that a player that keeps a wrong password cannot lock the administrator
// out.
//
// Players send their login with every request, a stream's included, and an
// argon2id check takes a few hundred milliseconds, one at a time. So a
// login that was right is remembered for a while, by a keyed hash of its
// username and password that lives only in memory, together with the hash
// it was checked against: a new password, or a removed login, makes the
// remembered one useless at once.
type Logins struct {
	store *store.Store
	limit *limiter
	now   func() time.Time
	key   []byte // keys the remembered logins

	mu       sync.Mutex
	known    map[[sha256.Size]byte]knownLogin
	checking map[[sha256.Size]byte]*loginCheck

	// waiting, if it is set, is called when a request starts to wait for
	// another request's check of the same login. Tests set it.
	waiting func()
}

// loginCheck is the check of a login that is under way. A player sends
// several requests at once when it starts, each with its login, and they
// share the one check: the same login asked for meanwhile is the same try.
type loginCheck struct {
	account int64  // the account that it is checked for, 0 if none has the username
	hash    string // the password hash that it is checked against
	done    chan struct{}
	right   bool  // set before done closes
	err     error // why it could not be checked, if it could not
}

// knownLogin is a login that was checked lately and was right.
type knownLogin struct {
	account int64
	hash    string // the password hash that it was checked against
	at      time.Time
}

// How long a right login is remembered, and how many are at most.
const (
	loginKnownFor  = 15 * time.Minute
	maxKnownLogins = 256
)

// ErrLogin is why a login or a token is refused: no account has it.
var ErrLogin = errors.New("admin: no account has this login")

// errNotChecked is the outcome of a login's check until it is made.
var errNotChecked = errors.New("admin: the login was not checked")

// LoginWait is why a login is refused before it is checked: its address
// has failed too often, and must wait For. AtOnce says that nothing need
// have been wrong: as many logins as may be are being checked.
type LoginWait struct {
	For    time.Duration
	AtOnce bool
}

func (e *LoginWait) Error() string {
	if e.AtOnce {
		return fmt.Sprintf("admin: too many logins are being checked at once; wait %s", e.For.Round(time.Second))
	}
	return fmt.Sprintf("admin: too many wrong logins from this address; wait %s", e.For.Round(time.Second))
}

// dummy is the hash checked against when no account has the username, so
// that a wrong username takes as long as a wrong password; made when it is
// first needed.
var (
	dummyOnce sync.Once
	dummy     string
)

func makeDummy() {
	h, err := HashPassword(context.Background(), "not the password of any account", DefaultParams)
	if err == nil {
		dummy = h
	}
}

// NewLogins returns a checker of the accounts' logins in st.
func NewLogins(st *store.Store) *Logins {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &Logins{store: st, limit: newLimiter(), now: time.Now, key: key,
		known: map[[sha256.Size]byte]knownLogin{}, checking: map[[sha256.Size]byte]*loginCheck{}}
}

// Check returns the account whose login is username and password, asked
// for from addr. It fails with *LoginWait while addr must wait, ErrLogin
// for a login that no account has, or the store's error.
//
// A login that is not remembered counts as a try from before it is
// checked, so that tries sent at once meet one another's count. A login
// that is being checked already is not checked twice: the requests that
// carry it wait for the one check, and count as the one try.
func (l *Logins) Check(ctx context.Context, username, password, addr string) (store.Account, error) {
	now := l.now()
	if wait := l.limit.wait(addr, now); wait > 0 {
		return store.Account{}, &LoginWait{For: wait}
	}
	acct, err := l.store.AccountByUsername(ctx, username)
	switch {
	case errors.Is(err, store.ErrNotFound):
		acct = store.Account{}
	case err != nil:
		return store.Account{}, err
	}
	has := acct.ID != 0 && acct.PasswordHash != ""
	k := l.keyOf(username, password)
	var c *loginCheck
	for c == nil {
		l.mu.Lock()
		if kl, ok := l.known[k]; has && ok && kl.account == acct.ID && kl.hash == acct.PasswordHash && now.Sub(kl.at) < loginKnownFor {
			l.mu.Unlock()
			return acct, nil
		}
		other := l.checking[k]
		if other == nil {
			try, wait, atOnce := l.limit.begin(addr, now)
			if try == nil {
				l.mu.Unlock()
				return store.Account{}, &LoginWait{For: wait, AtOnce: atOnce}
			}
			c = &loginCheck{account: acct.ID, hash: acct.PasswordHash, done: make(chan struct{}), err: errNotChecked}
			l.checking[k] = c
			l.mu.Unlock()
			func() {
				defer func() {
					// Whatever happened, a panic included, no
					// request goes on waiting for the check, and a
					// try whose outcome was not told counts for
					// nothing.
					try.drop()
					l.mu.Lock()
					delete(l.checking, k)
					l.mu.Unlock()
					close(c.done)
				}()
				c.right, c.err = l.check(ctx, k, acct, has, password, try, now)
			}()
			break
		}
		l.mu.Unlock()
		if l.waiting != nil {
			l.waiting()
		}
		select {
		case <-other.done:
		case <-ctx.Done():
			return store.Account{}, ctx.Err()
		}
		if other.err == nil && other.account == acct.ID && other.hash == acct.PasswordHash {
			c = other
		}
		// Otherwise the check that this request waited for was not
		// made, as when its player went away, or was made against a
		// password that has changed since: it looks again, and makes
		// its own.
	}
	switch {
	case c.err != nil:
		return store.Account{}, c.err
	case c.right:
		return acct, nil
	}
	return store.Account{}, ErrLogin
}

// check checks a login that is counted as try, and tells try its outcome.
// A wrong username takes as long as a wrong password. A right login is
// remembered under k.
func (l *Logins) check(ctx context.Context, k [sha256.Size]byte, acct store.Account, has bool, password string, try *try, now time.Time) (bool, error) {
	hash := acct.PasswordHash
	if !has {
		dummyOnce.Do(makeDummy)
		hash = dummy
	}
	right, err := CheckPassword(ctx, hash, password)
	if err != nil && !errors.Is(err, ErrBadHash) {
		try.drop()
		return false, err
	}
	if right && has {
		l.remember(k, knownLogin{account: acct.ID, hash: acct.PasswordHash, at: now})
		try.right()
		return true, nil
	}
	try.wrong(now)
	return false, nil
}

// Token returns the account whose playlist token is token. It fails with
// ErrLogin for a token that no account has. Wrong tokens are not slowed
// down: a token holds 256 random bits, which no one guesses, and an
// address that keeps an old token after a new one was made should not
// keep the same device's right logins waiting.
func (l *Logins) Token(ctx context.Context, token string) (store.Account, error) {
	acct, err := l.store.AccountByToken(ctx, token)
	if errors.Is(err, store.ErrNotFound) {
		return store.Account{}, ErrLogin
	}
	return acct, err
}

// keyOf returns the key by which a login is remembered: an HMAC of its
// username, whatever its case, and password, under a key that lives only
// in memory.
func (l *Logins) keyOf(username, password string) [sha256.Size]byte {
	m := hmac.New(sha256.New, l.key)
	m.Write([]byte(strings.ToLower(username)))
	m.Write([]byte{0})
	m.Write([]byte(password))
	var k [sha256.Size]byte
	copy(k[:], m.Sum(nil))
	return k
}

// remember keeps a right login, forgetting the oldest when there are too
// many.
func (l *Logins) remember(k [sha256.Size]byte, kl knownLogin) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.known[k]; !ok && len(l.known) >= maxKnownLogins {
		var oldest [sha256.Size]byte
		var at time.Time
		first := true
		for key, v := range l.known {
			if first || v.at.Before(at) {
				oldest, at, first = key, v.at, false
			}
		}
		delete(l.known, oldest)
	}
	l.known[k] = kl
}
