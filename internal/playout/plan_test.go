// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones of the tests, wherever they run

	"overscan.gureet.ca/internal/store"
)

// films returns n films that last minutes each, named from first.
func films(first int64, n int, minutes float64) []store.OwnItem {
	var out []store.OwnItem
	for i := range n {
		id := first + int64(i)
		out = append(out, store.OwnItem{TitleID: id, Name: fmt.Sprintf("Film %d", id), Length: minutes * 60})
	}
	return out
}

// episodes returns n episodes of series id, of minutes each.
func episodes(id int64, n int, minutes float64) []store.OwnItem {
	var out []store.OwnItem
	for i := range n {
		out = append(out, store.OwnItem{TitleID: id, EpisodeID: id*100 + int64(i+1), Name: fmt.Sprintf("Show %d E%d", id, i+1),
			Length: minutes * 60})
	}
	return out
}

// names returns the programmes' names.
func names(ps []store.OwnProgramme) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

// timed writes programmes as "07:00 Film 1" lines, with their lists.
func timed(ps []store.OwnProgramme, zone *time.Location) string {
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "%s %s", p.Start.In(zone).Format("Mon 15:04"), p.Name)
		if p.List != 0 {
			fmt.Fprintf(&b, " [%d]", p.List)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// A shuffled list plays every item once in each round, in an order of its
// own each round, never one item twice in a row, and the same order again
// when it is laid out again, all at once or a part at a time.
func TestShuffledPlaysEachOnceARound(t *testing.T) {
	const n = 7
	p := Plan{Seed: 4, Main: List{Items: films(1, n, 30), Order: store.OrderShuffled}}
	all := p.Layout(nil, noon, noon, noon.Add(time.Duration(6*n)*30*time.Minute), true, 1000)
	if len(all) != 6*n {
		t.Fatalf("%d programmes, want %d", len(all), 6*n)
	}
	listed := names(Layout(p.Main.Items, nil, noon, noon.Add(n*30*time.Minute)))
	differs := false
	for r := range 6 {
		round := names(all[r*n : (r+1)*n])
		sorted := slices.Sorted(slices.Values(round))
		if !slices.Equal(sorted, slices.Sorted(slices.Values(listed))) {
			t.Errorf("round %d plays %v, not each item once", r, round)
		}
		differs = differs || !slices.Equal(round, listed)
		for i, x := range all[r*n : (r+1)*n] {
			if x.Round != r || x.Item != i || x.List != 0 {
				t.Errorf("round %d, item %d: %+v", r, i, x)
			}
		}
	}
	if !differs {
		t.Error("every round plays as listed")
	}
	for i := 1; i < len(all); i++ {
		if all[i].Name == all[i-1].Name {
			t.Errorf("%s plays twice in a row at %d", all[i].Name, i)
		}
	}
	if again := p.Layout(nil, noon, noon, all[len(all)-1].Stop, true, 1000); !slices.Equal(names(again), names(all)) {
		t.Error("laid out again, the shuffle is another")
	}
	// Laid out a part at a time, from the last programme of each part.
	var parts []store.OwnProgramme
	places := map[int64]store.OwnProgramme{}
	at, fresh := noon, true
	for len(parts) < len(all) {
		part := p.Layout(places, at, at, at.Add(100*time.Minute), fresh, 1000)
		parts = append(parts, part...)
		last := part[len(part)-1]
		places[0], at, fresh = last, last.Stop, false
	}
	if !slices.Equal(names(parts[:len(all)]), names(all)) {
		t.Errorf("a part at a time:\n%v\nall at once:\n%v", names(parts[:len(all)]), names(all))
	}
	// Another channel shuffles another way.
	other := p
	other.Seed = 5
	if slices.Equal(names(other.Layout(nil, noon, noon, all[len(all)-1].Stop, true, 1000)), names(all)) {
		t.Error("two channels shuffle the same way")
	}
}

// A list with its shows mixed plays every item once in each round, each
// show's episodes in their order, with the shows spread through it.
func TestMixedKeepsEachShowsOrder(t *testing.T) {
	items := append(append(episodes(10, 6, 20), episodes(20, 3, 20)...), films(1, 2, 20)...)
	p := Plan{Seed: 9, Main: List{Items: items, Order: store.OrderMixed}}
	n := len(items)
	all := p.Layout(nil, noon, noon, noon.Add(time.Duration(4*n)*20*time.Minute), true, 1000)
	if len(all) != 4*n {
		t.Fatalf("%d programmes, want %d", len(all), 4*n)
	}
	for r := range 4 {
		round := names(all[r*n : (r+1)*n])
		for _, s := range []int64{10, 20} {
			var eps []string
			for _, name := range round {
				if strings.HasPrefix(name, fmt.Sprintf("Show %d ", s)) {
					eps = append(eps, name)
				}
			}
			want := names(ownItems(episodes(s, map[int64]int{10: 6, 20: 3}[s], 20)).asProgrammes())
			if !slices.Equal(eps, want) {
				t.Errorf("round %d plays show %d as %v", r, s, eps)
			}
		}
		// The long show does not play its episodes all together.
		if strings.HasPrefix(round[0], "Show 10") && strings.HasPrefix(round[5], "Show 10") &&
			slices.Equal(round[:6], names(ownItems(episodes(10, 6, 20)).asProgrammes())) {
			t.Errorf("round %d plays show 10 straight through: %v", r, round)
		}
	}
}

// asProgrammes makes items into programmes, for their names.
func (items ownItems) asProgrammes() []store.OwnProgramme {
	var out []store.OwnProgramme
	for _, it := range items {
		out = append(out, store.OwnProgramme{Name: it.Name})
	}
	return out
}

type ownItems []store.OwnItem

// The days of the tests: 7 December 2026 is a Monday.
var monday = time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

// A block takes over once the programme that plays at its time has ended,
// plays its own list, and the main list follows once its last programme
// ends after its time; each list goes on the next day from where it
// stopped.
func TestBlockTakesOverWhenTheProgrammeEnds(t *testing.T) {
	cartoons := Block{List: List{Key: 7, Items: episodes(30, 5, 20), Order: store.OrderListed}, Days: 1 | 2,
		Start: 7 * 60, Stop: 8 * 60}
	p := Plan{Seed: 1, Main: List{Items: films(1, 3, 50), Order: store.OrderListed}, Blocks: []Block{cartoons}, Zone: time.UTC}
	got := timed(p.Layout(nil, monday.Add(6*time.Hour), monday.Add(6*time.Hour), monday.Add(9*time.Hour), true, 1000), time.UTC)
	want := `Mon 06:00 Film 1
Mon 06:50 Film 2
Mon 07:40 Show 30 E1 [7]
Mon 08:00 Film 3
Mon 08:50 Film 1
`
	if got != want {
		t.Errorf("Monday morning:\n%swant\n%s", got, want)
	}
	// Laid out to Wednesday: Tuesday's block goes on from Monday's last
	// episode, and Wednesday has none.
	all := p.Layout(nil, monday.Add(6*time.Hour), monday.Add(6*time.Hour), monday.Add(57*time.Hour), true, 1000)
	var tuesday, wednesday []string
	for _, x := range all {
		switch d := x.Start.Sub(monday); {
		case x.List == 7 && d >= 24*time.Hour && d < 48*time.Hour:
			tuesday = append(tuesday, x.Name)
		case x.List == 7 && d >= 48*time.Hour:
			wednesday = append(wednesday, x.Name)
		}
	}
	if len(tuesday) == 0 || tuesday[0] != "Show 30 E2" || len(wednesday) != 0 {
		t.Errorf("Tuesday's block %v, Wednesday's %v", tuesday, wednesday)
	}
}

// A block that starts on time starts at its time: the last programme
// before it ends by then, and nothing is laid out between them.
func TestBlockStartsOnTime(t *testing.T) {
	cartoons := Block{List: List{Key: 7, Items: episodes(30, 5, 20), Order: store.OrderListed}, Days: store.AllDays,
		Start: 7 * 60, Stop: 8 * 60, OnTime: true}
	p := Plan{Seed: 1, Main: List{Items: films(1, 3, 50), Order: store.OrderListed}, Blocks: []Block{cartoons}, Zone: time.UTC}
	got := timed(p.Layout(nil, monday.Add(6*time.Hour), monday.Add(6*time.Hour), monday.Add(9*time.Hour), true, 1000), time.UTC)
	want := `Mon 06:00 Film 1
Mon 07:00 Show 30 E1 [7]
Mon 07:20 Show 30 E2 [7]
Mon 07:40 Show 30 E3 [7]
Mon 08:00 Film 2
Mon 08:50 Film 3
`
	if got != want {
		t.Errorf("Monday morning:\n%swant\n%s", got, want)
	}
	// A layout of nothing before starts at once, even across the block's
	// time.
	got = timed(p.Layout(nil, monday.Add(6*time.Hour+30*time.Minute), monday.Add(6*time.Hour+30*time.Minute),
		monday.Add(8*time.Hour), true, 1000), time.UTC)
	if want := "Mon 06:30 Film 1\nMon 07:20 Show 30 E1 [7]\nMon 07:40 Show 30 E2 [7]\n"; got != want {
		t.Errorf("a new schedule at 06:30:\n%swant\n%s", got, want)
	}
}

// A block that runs past midnight holds the small hours of the day after
// the one that it starts on, and a list with nothing that can play leaves
// its time to the card.
func TestBlockPastMidnight(t *testing.T) {
	late := Block{List: List{Key: 3, Items: films(40, 2, 45), Order: store.OrderListed}, Days: 1, // Monday nights
		Start: 23 * 60, Stop: 60, OnTime: true}
	p := Plan{Seed: 1, Main: List{Items: []store.OwnItem{{TitleID: 9, Name: "Unknown"}}, Order: store.OrderListed},
		Blocks: []Block{late}, Zone: time.UTC}
	got := timed(p.Layout(nil, monday.Add(22*time.Hour), monday.Add(22*time.Hour), monday.Add(26*time.Hour), true, 1000), time.UTC)
	want := `Mon 23:00 Film 40 [3]
Mon 23:45 Film 41 [3]
Tue 00:30 Film 40 [3]
`
	if got != want {
		t.Errorf("Monday night:\n%swant\n%s", got, want)
	}
}

// Blocks keep their days and times through a change of the clocks.
func TestBlocksKeepTheLocalTime(t *testing.T) {
	zone, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	news := Block{List: List{Key: 5, Items: films(50, 1, 30), Order: store.OrderListed}, Days: store.AllDays,
		Start: 18 * 60, Stop: 18*60 + 30, OnTime: true}
	p := Plan{Seed: 1, Main: List{Items: films(1, 1, 60), Order: store.OrderListed}, Blocks: []Block{news}, Zone: zone}
	// The clocks go forward on 29 March 2026, and back on 25 October.
	for _, day := range []time.Time{time.Date(2026, 3, 28, 12, 0, 0, 0, zone), time.Date(2026, 10, 24, 12, 0, 0, 0, zone)} {
		list := p.Layout(nil, day, day, day.Add(72*time.Hour), true, 1000)
		seen := 0
		for _, x := range list {
			if x.List == 5 {
				seen++
				if l := x.Start.In(zone); l.Hour() != 18 || l.Minute() != 0 {
					t.Errorf("the news at %s", l)
				}
			}
		}
		if seen != 3 {
			t.Errorf("the news played %d times in three days from %s", seen, day)
		}
	}
}

// What a schedule is made of changes its keys: an order, and a block's
// days and times; a plan of a main list in order keeps D162's.
func TestPlanKeys(t *testing.T) {
	items := films(1, 3, 30)
	base := Plan{Main: List{Items: items, Order: store.OrderListed}}
	if base.Keys() != playableKeys(items) {
		t.Error("a list in order has other keys than before blocks")
	}
	shuffled := Plan{Main: List{Items: items, Order: store.OrderShuffled}}
	block := Block{List: List{Key: 2, Items: items, Order: store.OrderListed}, Days: 1, Start: 60, Stop: 120}
	withBlock := Plan{Main: base.Main, Blocks: []Block{block}}
	later := block
	later.Start = 90
	withLater := Plan{Main: base.Main, Blocks: []Block{later}}
	onTime := block
	onTime.OnTime = true
	withOnTime := Plan{Main: base.Main, Blocks: []Block{onTime}}
	seen := map[string]bool{}
	for _, p := range []Plan{base, shuffled, withBlock, withLater, withOnTime} {
		if k := p.Keys(); seen[k] {
			t.Errorf("two plans share the keys %s", k)
		} else {
			seen[k] = true
		}
	}
}

// before gives the place from which a list goes on with a programme of
// it, in any order.
func TestBeforeAProgramme(t *testing.T) {
	for _, order := range []string{store.OrderListed, store.OrderShuffled, store.OrderMixed} {
		l := List{Key: 3, Items: append(episodes(10, 3, 30), films(1, 3, 30)...), Order: order}
		p := Plan{Seed: 2, Blocks: []Block{{List: l, Days: store.AllDays, Start: 0, Stop: 23*60 + 59}}, Zone: time.UTC}
		all := p.Layout(nil, monday, monday, monday.Add(10*time.Hour), true, 1000)
		for i := 1; i < len(all); i++ {
			b, ok := l.before(2, all[i], all[i].Start)
			if !ok {
				t.Fatalf("%s: no place before %+v", order, all[i])
			}
			again := p.Layout(map[int64]store.OwnProgramme{3: b}, all[i].Start, all[i].Start, all[i].Stop, false, 1)
			if len(again) != 1 || again[0].Name != all[i].Name || again[0].Round != all[i].Round {
				t.Errorf("%s: going on before %s gives %v", order, all[i].Name, names(again))
			}
		}
		if _, ok := l.before(2, all[0], monday); ok {
			t.Errorf("%s: a place before the first programme", order)
		}
	}
}
