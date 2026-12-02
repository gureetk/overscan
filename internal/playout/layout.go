// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"math"
	"time"

	"overscan.gureet.ca/internal/store"
)

// minLength is the shortest a film or an episode may be to be laid out: one
// whose length is not known yet, 0, waits its turn (D158).
const minLength = time.Second

// keepPast is how far back a layout that catches up keeps programmes: a
// channel whose server was off lays out only what ended since then.
const keepPast = 24 * time.Hour

// maxCatchUp is how far back a layout of a channel with blocks reckons its
// lists' places after the server was off: from further back, each list
// goes on from where it stopped (D163).
const maxCatchUp = 14 * 24 * time.Hour

// length returns how long an item lasts, to the millisecond.
func length(it store.OwnItem) time.Duration {
	return time.Duration(math.Round(it.Length*1000)) * time.Millisecond
}

// place is where a list is in a layout: the round, and the place in that
// round's order of what plays next.
type place struct {
	l        *List
	seed     int64
	round, k int
	perm     []int // the order of round permRound
	permOf   int
	hasPerm  bool
	playable bool // the list holds an item whose length is known
}

// newPlace returns the place of a list that goes on after p, the last
// programme laid out of it, or from the top where there is none: after p's
// film or episode where it is still at p's place in its round, else after
// the first of the round that is the same film or episode, else at the
// item that now has p's place, since the list lost it.
func newPlace(l *List, seed int64, p *store.OwnProgramme) *place {
	s := &place{l: l, seed: seed}
	for _, it := range l.Items {
		if length(it) >= minLength {
			s.playable = true
			break
		}
	}
	n := len(l.Items)
	if p == nil || n == 0 {
		return s
	}
	perm := s.order(p.Round)
	at := func(i int) bool {
		return same(l.Items[perm[i]], store.OwnItem{TitleID: p.TitleID, EpisodeID: p.EpisodeID})
	}
	k := -1
	if p.Item >= 0 && p.Item < n && at(p.Item) {
		k = p.Item
	} else {
		for i := range perm {
			if at(i) {
				k = i
				break
			}
		}
	}
	if k < 0 {
		s.round, s.k = p.Round, max(0, min(p.Item, n-1))
		return s
	}
	s.round, s.k = p.Round, k
	s.advance()
	return s
}

// order returns the order of round r, which it keeps for the next call.
func (s *place) order(r int) []int {
	if !s.hasPerm || s.permOf != r {
		s.perm, s.permOf, s.hasPerm = s.l.order(s.seed, r), r, true
	}
	return s.perm
}

// advance moves the place on by one item, to the next round after the
// last.
func (s *place) advance() {
	if s.k++; s.k >= len(s.l.Items) {
		s.k, s.round = 0, s.round+1
	}
}

// next returns the next item that can be laid out, with its round and its
// place in it, passing over those whose lengths are not known; false if
// the list has none.
func (s *place) next() (store.OwnItem, int, int, bool) {
	if !s.playable {
		return store.OwnItem{}, 0, 0, false
	}
	for range len(s.l.Items) + 1 {
		it := s.l.Items[s.order(s.round)[s.k]]
		if length(it) >= minLength {
			return it, s.round, s.k, true
		}
		s.advance()
	}
	return store.OwnItem{}, 0, 0, false
}

// before returns a programme of list l that ends at at, after which the
// list goes on with p, for a layout that starts there: false where p is
// the first of the list's first round, or the list no longer holds it, so
// that the list starts from the top.
func (l List) before(seed int64, p store.OwnProgramme, at time.Time) (store.OwnProgramme, bool) {
	n := len(l.Items)
	if n == 0 {
		return store.OwnProgramme{}, false
	}
	s := &place{l: &l, seed: seed}
	perm := s.order(p.Round)
	k := -1
	want := store.OwnItem{TitleID: p.TitleID, EpisodeID: p.EpisodeID}
	if p.Item >= 0 && p.Item < n && same(l.Items[perm[p.Item]], want) {
		k = p.Item
	} else {
		for i := range perm {
			if same(l.Items[perm[i]], want) {
				k = i
				break
			}
		}
	}
	if k < 0 {
		return store.OwnProgramme{}, false
	}
	round, prev := p.Round, k-1
	if prev < 0 {
		if round == 0 {
			return store.OwnProgramme{}, false
		}
		round, prev = round-1, n-1
	}
	it := l.Items[s.order(round)[prev]]
	return store.OwnProgramme{Start: at, Stop: at, TitleID: it.TitleID, EpisodeID: it.EpisodeID, Item: prev, Round: round,
		List: l.Key, Name: it.Name}, true
}

// roundLength returns how long a round of l lasts: the lengths of its
// items that are known.
func (l List) roundLength() time.Duration {
	var d time.Duration
	for _, it := range l.Items {
		if x := length(it); x >= minLength {
			d += x
		}
	}
	return d
}

// Layout returns the programmes of a channel that plays items in order, and
// then from the top again, from the end of last, or from from where nothing
// was laid out, until until, as Plan.Layout lays them out.
func Layout(items []store.OwnItem, last *store.OwnProgramme, from, until time.Time) []store.OwnProgramme {
	p := Plan{Main: List{Items: items, Order: store.OrderListed}}
	places := map[int64]store.OwnProgramme{}
	at, fresh := from, true
	if last != nil {
		places[0] = *last
		at, fresh = last.Stop, false
	}
	return p.Layout(places, at, from, until, fresh, math.MaxInt)
}

// Layout returns the programmes of a channel from at, where its schedule
// goes on, until until, whether anyone watches or not: each a film or an
// episode, from its start, for its length, one after the other. Each list
// goes on from its place in places, the last programme laid out of it, or
// from the top. Outside its blocks, the channel plays its main list; in a
// block, the block's list. A block starts when the programme that plays at
// its time ends; one that starts on time starts at its time, the last
// programme before it being one that ends by then, and nothing is laid out
// between them, so the card fills that time (D163). An item whose length
// is not known is passed over. fresh says that nothing was laid out before
// at: the first programme starts at at even before a block that starts on
// time.
//
// Where at is long before from, as after the server was off, the layout
// reckons the lists' places since then, whole rounds of a channel without
// blocks at once, and leaves out programmes that ended keepPast before
// from; for a channel with blocks, from no further back than maxCatchUp.
// It returns at most most programmes that end after from, and at most most
// of those that ended before, the last.
func (p Plan) Layout(places map[int64]store.OwnProgramme, at, from, until time.Time, fresh bool, most int) []store.OwnProgramme {
	lists := []*List{&p.Main}
	for i := range p.Blocks {
		lists = append(lists, &p.Blocks[i].List)
	}
	state := map[int64]*place{}
	playable := false
	for _, l := range lists {
		var last *store.OwnProgramme
		if pl, ok := places[l.Key]; ok {
			last = &pl
		}
		s := newPlace(l, p.Seed, last)
		state[l.Key] = s
		playable = playable || s.playable
	}
	if !playable || most <= 0 {
		return nil
	}
	most = min(most, 1<<30)
	keepFrom := from.Add(-keepPast)
	if behind := keepFrom.Sub(at); len(p.Blocks) == 0 {
		if round := p.Main.roundLength(); behind > round {
			n := behind / round
			at = at.Add(n * round)
			state[0].round += int(n)
		}
	} else if behind > maxCatchUp {
		at = keepFrom
	}

	var past, ahead []store.OwnProgramme
	var cur *place
	var seg time.Time // until when cur and the next block hold
	var next window
	hasNext := false
	first := true
	for at.Before(until) && len(ahead) < most {
		if cur == nil || !at.Before(seg) {
			w, in := p.windowAt(at)
			next, hasNext = p.nextStart(at)
			cur, seg = state[0], until
			if in {
				cur, seg = state[w.b.Key], w.stop
			}
			if hasNext && next.start.Before(seg) {
				seg = next.start
			}
		}
		it, round, k, ok := cur.next()
		if !ok {
			// Nothing of this list can play: the card until what follows.
			at = seg
			continue
		}
		stop := at.Add(length(it))
		if hasNext && next.b.OnTime && stop.After(next.start) && !(fresh && first) {
			// It would run into a block that starts on time.
			at = next.start
			continue
		}
		cur.advance()
		prog := store.OwnProgramme{Start: at, Stop: stop, TitleID: it.TitleID, EpisodeID: it.EpisodeID, Item: k, Round: round,
			List: cur.l.Key, Name: it.Name}
		switch {
		case stop.After(from):
			ahead = append(ahead, prog)
		case stop.After(keepFrom):
			if past = append(past, prog); len(past) >= 2*most {
				past = append(past[:0], past[len(past)-most:]...)
			}
		}
		at, first = stop, false
	}
	if len(past) > most {
		past = past[len(past)-most:]
	}
	return append(past, ahead...)
}
