// SPDX-License-Identifier: AGPL-3.0-or-later

package output

import (
	"context"
	"net/http"
	"sync"
	"time"

	"overscan.gureet.ca/internal/stall"
)

// guidesAtOnce is how many guides the players of one account read at a time
// (D172). Several players of a household read theirs at about the same time,
// and the guide of a large lineup takes a while to read out of the database.
const guidesAtOnce = 2

// Downloads looks after what players download from the outputs, the
// playlists, guides and lists of all of them: a download ends once its
// player has taken nothing for a minute, and an account's players read two
// guides at a time (D172).
type Downloads struct {
	// Stall is how long a player may take nothing, which tests shorten.
	Stall time.Duration
	// AtOnce is how many guides an account's players read at a time, which
	// tests raise.
	AtOnce int

	mu     sync.Mutex
	guides map[int64]*turns // by account
}

// turns is whose turn it is to read an account's guides.
type turns struct {
	taken chan struct{} // holds one for each guide that is being read
	users int           // the requests that read a guide or wait to
}

// NewDownloads returns what the outputs of a server share.
func NewDownloads() *Downloads {
	return &Downloads{Stall: stall.Wait, AtOnce: guidesAtOnce, guides: map[int64]*turns{}}
}

// Handler answers requests with fn, and ends one whose player has taken
// nothing for a while.
func (d *Downloads) Handler(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := stall.New(w, d.Stall)
		defer sw.Done()
		fn(sw, r)
	}
}

// Guide waits until an account's players read fewer guides than they may,
// and takes a place, which done gives back. It fails if ctx ends first, as
// it does when the player leaves.
func (d *Downloads) Guide(ctx context.Context, accountID int64) (done func(), err error) {
	d.mu.Lock()
	t := d.guides[accountID]
	if t == nil {
		t = &turns{taken: make(chan struct{}, d.AtOnce)}
		d.guides[accountID] = t
	}
	t.users++
	d.mu.Unlock()
	leave := func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if t.users--; t.users == 0 {
			delete(d.guides, accountID)
		}
	}
	select {
	case t.taken <- struct{}{}:
		return func() { <-t.taken; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
