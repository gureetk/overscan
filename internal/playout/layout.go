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

// length returns how long an item lasts, to the millisecond.
func length(it store.OwnItem) time.Duration {
	return time.Duration(math.Round(it.Length*1000)) * time.Millisecond
}

// next returns the place in items of what follows last, which was laid out
// at last.Item: the item after it where it is still there, else the item
// after the first one that is the same film or episode, else the item that
// now has its place, since the list lost it.
func next(items []store.OwnItem, last store.OwnProgramme) int {
	same := func(it store.OwnItem) bool { return it.TitleID == last.TitleID && it.EpisodeID == last.EpisodeID }
	if last.Item < len(items) && same(items[last.Item]) {
		return (last.Item + 1) % len(items)
	}
	for i, it := range items {
		if same(it) {
			return (i + 1) % len(items)
		}
	}
	return min(last.Item, len(items)-1)
}

// before returns a programme that ends at at, after which items go on with
// p's film or episode, for a layout that starts there: false where items no
// longer hold it.
func before(items []store.OwnItem, p store.OwnProgramme, at time.Time) (store.OwnProgramme, bool) {
	k := -1
	if p.Item < len(items) && items[p.Item].TitleID == p.TitleID && items[p.Item].EpisodeID == p.EpisodeID {
		k = p.Item
	} else {
		for i, it := range items {
			if it.TitleID == p.TitleID && it.EpisodeID == p.EpisodeID {
				k = i
				break
			}
		}
	}
	if k < 0 {
		return store.OwnProgramme{}, false
	}
	prev := (k + len(items) - 1) % len(items)
	it := items[prev]
	return store.OwnProgramme{Start: at, Stop: at, TitleID: it.TitleID, EpisodeID: it.EpisodeID, Item: prev, Name: it.Name}, true
}

// Layout returns the programmes of a channel that plays items in order, and
// then from the top again, from the end of last, or from from where nothing
// was laid out, until until: each a film or an episode, from its start,
// for its length, one after the other, whether anyone watches or not. An
// item whose length is not known is passed over. Where last ended long
// before from, as after the server was off, whole rounds of the list are
// passed over, and programmes that ended keepPast before from are left
// out, so that the layout keeps to the clock without laying out every
// programme since.
func Layout(items []store.OwnItem, last *store.OwnProgramme, from, until time.Time) []store.OwnProgramme {
	if len(items) == 0 {
		return nil
	}
	var round time.Duration
	for _, it := range items {
		if l := length(it); l >= minLength {
			round += l
		}
	}
	if round == 0 {
		return nil
	}
	at, k := from, 0
	if last != nil {
		at, k = last.Stop, next(items, *last)
	}
	if behind := from.Add(-keepPast).Sub(at); behind > round {
		at = at.Add(behind / round * round)
	}
	var out []store.OwnProgramme
	for skipped := 0; at.Before(until) && skipped < len(items); k = (k + 1) % len(items) {
		it := items[k]
		l := length(it)
		if l < minLength {
			skipped++
			continue
		}
		skipped = 0
		stop := at.Add(l)
		if stop.After(from.Add(-keepPast)) {
			out = append(out, store.OwnProgramme{Start: at, Stop: stop, TitleID: it.TitleID, EpisodeID: it.EpisodeID,
				Item: k, Name: it.Name})
		}
		at = stop
	}
	return out
}
