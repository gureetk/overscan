// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Orders and blocks by time of day (D163). A channel plays its main list
// outside its blocks, and each block's list within its block. Each list
// plays in the order listed, shuffled, or with its shows mixed, a round at
// a time: every item of the list once in each round. A round's order
// follows from the channel, the list and the round's number alone, so a
// restart makes no other; and each list goes on from the last programme
// laid out of it, its place.

// Plan is what a channel plays: its main list and its blocks.
type Plan struct {
	// Seed seeds the channel's shuffles: its ID.
	Seed   int64
	Main   List
	Blocks []Block
	// Zone is the time zone whose days and times the blocks keep: the
	// server's, time.Local, where nil.
	Zone *time.Location
}

// List is a list of films and episodes, in the order listed, and the order
// in which it plays.
type List struct {
	// Key is 0 for the main list, else the block's ID.
	Key   int64
	Items []store.OwnItem
	Order string // store.OrderListed, OrderShuffled or OrderMixed
}

// Block is a block of a channel's week: its days, the time it starts and
// the time it ends, and its list.
type Block struct {
	List
	Days   int // a bit for each day, Monday 1 to Sunday 64
	Start  int // minutes after midnight
	Stop   int // minutes after midnight; before Start, the next day
	OnTime bool
}

// list returns the plan's list whose key is key, and nil if it has none.
func (p *Plan) list(key int64) *List {
	if key == 0 {
		return &p.Main
	}
	for i := range p.Blocks {
		if p.Blocks[i].Key == key {
			return &p.Blocks[i].List
		}
	}
	return nil
}

// Keys names, as a hash, what a schedule can be made of: each list's
// order and the items whose lengths are known, in their order, with their
// lengths in whole seconds, and each block's days and times. A change to
// any lays the schedule out again (D162).
func (p Plan) Keys() string {
	h := sha256.New()
	n := 0
	list := func(l List) {
		fmt.Fprintf(h, "list %d %s:", l.Key, l.Order)
		for _, it := range l.Items {
			if d := length(it); d >= minLength {
				fmt.Fprintf(h, "%d/%d/%d;", it.TitleID, it.EpisodeID, int64(d/time.Second))
				n++
			}
		}
	}
	if len(p.Blocks) == 0 && p.Main.Order == store.OrderListed {
		// As D162 made it, so that an upgrade lays nothing out again.
		return playableKeys(p.Main.Items)
	}
	list(p.Main)
	for _, b := range p.Blocks {
		fmt.Fprintf(h, "block %d %d-%d %v ", b.Days, b.Start, b.Stop, b.OnTime)
		list(b.List)
	}
	if n == 0 {
		return "none"
	}
	return hex.EncodeToString(h.Sum(nil))
}

// playableKeys names, as a hash, the items that a schedule can hold, those
// whose lengths are known, in their order, with their lengths in whole
// seconds: a new length lays the schedule out again too.
func playableKeys(items []store.OwnItem) string {
	h := sha256.New()
	n := 0
	for _, it := range items {
		if l := length(it); l >= minLength {
			fmt.Fprintf(h, "%d/%d/%d;", it.TitleID, it.EpisodeID, int64(l/time.Second))
			n++
		}
	}
	if n == 0 {
		return "none"
	}
	return hex.EncodeToString(h.Sum(nil))
}

// mix mixes numbers into one, as SplitMix64 does: the same numbers always
// give the same, whatever the version of Go.
func mix(xs ...int64) uint64 {
	h := uint64(0x9E3779B97F4A7C15)
	for _, x := range xs {
		h ^= uint64(x)
		h += 0x9E3779B97F4A7C15
		h = (h ^ h>>30) * 0xBF58476D1CE4E5B9
		h = (h ^ h>>27) * 0x94D049BB133111EB
		h ^= h >> 31
	}
	return h
}

// unit maps a mixed number into [0, 1).
func unit(h uint64) float64 { return float64(h>>11) / (1 << 53) }

// same reports whether two items are the same film or episode.
func same(a, b store.OwnItem) bool { return a.TitleID == b.TitleID && a.EpisodeID == b.EpisodeID }

// order returns the places in l.Items of the items of round r, in the
// order in which they play.
func (l List) order(seed int64, r int) []int {
	n := len(l.Items)
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	switch {
	case n < 3 || l.Order == store.OrderListed || l.Order == "":
		// Two items take turns, whatever the order.
		return out
	case l.Order == store.OrderShuffled:
		return l.shuffled(seed, r)
	}
	return l.mixed(seed, r)
}

// shuffled returns round r of l in its shuffled order, in which a round
// never starts with what the round before ended with.
func (l List) shuffled(seed int64, r int) []int {
	keyed := func(r int) []int {
		n := len(l.Items)
		keys := make([]uint64, n)
		seen := map[[2]int64]int64{}
		for i, it := range l.Items {
			id := [2]int64{it.TitleID, it.EpisodeID}
			keys[i] = mix(seed, l.Key, int64(r), it.TitleID, it.EpisodeID, seen[id])
			seen[id]++
		}
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		slices.SortStableFunc(out, func(a, b int) int { return cmp.Compare(keys[a], keys[b]) })
		return out
	}
	out := keyed(r)
	if r > 0 {
		before := keyed(r - 1)
		if same(l.Items[out[0]], l.Items[before[len(before)-1]]) {
			out[0], out[1] = out[1], out[0]
		}
	}
	return out
}

// showOf names the show that an item belongs to, for a mixed order: an
// episode's series, or a film of its own.
func showOf(it store.OwnItem) [2]int64 {
	if it.EpisodeID != 0 {
		return [2]int64{it.TitleID, 0}
	}
	return [2]int64{it.TitleID, 1}
}

// mixed returns round r of l with its shows mixed: each show's items in
// their order, spread through the round, each show's at a place of its
// own; and a round that would start with what the round before ended with
// starts with the next show's instead, where that keeps the order.
func (l List) mixed(seed int64, r int) []int {
	keyed := func(r int) []int {
		count := map[[2]int64]int{}
		for _, it := range l.Items {
			count[showOf(it)]++
		}
		n := len(l.Items)
		keys := make([]float64, n)
		at := map[[2]int64]int{}
		for i, it := range l.Items {
			s := showOf(it)
			j := at[s]
			at[s]++
			keys[i] = (float64(j) + unit(mix(seed, l.Key, int64(r), s[0], s[1], int64(j)))) / float64(count[s])
		}
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		slices.SortStableFunc(out, func(a, b int) int { return cmp.Compare(keys[a], keys[b]) })
		return out
	}
	out := keyed(r)
	if r > 0 {
		before := keyed(r - 1)
		first, second := l.Items[out[0]], l.Items[out[1]]
		if same(first, l.Items[before[len(before)-1]]) && showOf(first) != showOf(second) {
			out[0], out[1] = out[1], out[0]
		}
	}
	return out
}

// window is the time that a block holds on one day: from its start to its
// end.
type window struct {
	b           *Block
	start, stop time.Time
}

// bit returns a day's bit in Block.Days.
func bit(d time.Weekday) int { return 1 << ((int(d) + 6) % 7) }

// on returns the block's window that starts on the day of y, m and d, and
// false if it does not play that day.
func (b *Block) on(y int, m time.Month, d int, zone *time.Location) (window, bool) {
	day := time.Date(y, m, d, 12, 0, 0, 0, zone)
	if b.Days&bit(day.Weekday()) == 0 {
		return window{}, false
	}
	start := time.Date(y, m, d, b.Start/60, b.Start%60, 0, 0, zone)
	stop := time.Date(y, m, d, b.Stop/60, b.Stop%60, 0, 0, zone)
	if b.Stop <= b.Start {
		stop = time.Date(y, m, d+1, b.Stop/60, b.Stop%60, 0, 0, zone)
	}
	if !stop.After(start) {
		return window{}, false // a day whose clocks change in the block
	}
	return window{b: b, start: start, stop: stop}, true
}

// zone returns the plan's time zone.
func (p *Plan) zone() *time.Location {
	if p.Zone == nil {
		return time.Local
	}
	return p.Zone
}

// windowAt returns the window of a block that holds t, and false if none
// does.
func (p *Plan) windowAt(t time.Time) (window, bool) {
	z := p.zone()
	y, m, d := t.In(z).Date()
	for i := range p.Blocks {
		b := &p.Blocks[i]
		for _, back := range []int{0, 1} {
			if w, ok := b.on(y, m, d-back, z); ok && !t.Before(w.start) && t.Before(w.stop) {
				return w, true
			}
		}
	}
	return window{}, false
}

// nextStart returns the first window of a block that starts after t, and
// false if none does within a week and a day.
func (p *Plan) nextStart(t time.Time) (window, bool) {
	z := p.zone()
	y, m, d := t.In(z).Date()
	var best window
	found := false
	for k := 0; k <= 8 && !found; k++ {
		for i := range p.Blocks {
			if w, ok := p.Blocks[i].on(y, m, d+k, z); ok && w.start.After(t) && (!found || w.start.Before(best.start)) {
				best, found = w, true
			}
		}
	}
	return best, found
}
