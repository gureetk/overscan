// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Monday to Friday, and Saturday and Sunday, in OwnBlock.Days.
const (
	weekdays = 1 | 2 | 4 | 8 | 16
	weekend  = 32 | 64
)

func TestOwnBlocks(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles, _, _, _ := ownLibrary(t, s)
	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: OwnRate24}, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickFilm, TitleID: titles["Quiet Harbour"]}}, at); err != nil {
		t.Fatal(err)
	}

	var pe *PickError
	for _, bad := range []OwnBlock{
		{Name: " ", Days: AllDays, Start: 60, Stop: 120, Order: OrderListed},
		{Name: "Mornings", Days: 0, Start: 60, Stop: 120, Order: OrderListed},
		{Name: "Mornings", Days: 128, Start: 60, Stop: 120, Order: OrderListed},
		{Name: "Mornings", Days: AllDays, Start: 60, Stop: 60, Order: OrderListed},
		{Name: "Mornings", Days: AllDays, Start: -1, Stop: 60, Order: OrderListed},
		{Name: "Mornings", Days: AllDays, Start: 60, Stop: 24 * 60, Order: OrderListed},
		{Name: "Mornings", Days: AllDays, Start: 60, Stop: 120, Order: "random"},
	} {
		if _, err := s.AddOwnBlock(ctx, id, bad, at); !errors.As(err, &pe) {
			t.Errorf("AddOwnBlock(%+v) = %v, want a PickError", bad, err)
		}
	}
	if _, err := s.AddOwnBlock(ctx, 999, OwnBlock{Name: "Mornings", Days: AllDays, Start: 60, Stop: 120, Order: OrderListed}, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("a block of no channel: %v", err)
	}

	mornings, err := s.AddOwnBlock(ctx, id, OwnBlock{Name: " Mornings ", Days: weekdays, Start: 7 * 60, Stop: 9 * 60, Order: OrderShuffled}, at)
	if err != nil {
		t.Fatal(err)
	}
	// Late nights run past midnight, on Saturdays and Sundays: into Sunday
	// and Monday mornings.
	late, err := s.AddOwnBlock(ctx, id, OwnBlock{Name: "Late", Days: weekend, Start: 23 * 60, Stop: 6*60 + 30, OnTime: true, Order: OrderMixed}, at)
	if err != nil {
		t.Fatal(err)
	}
	// Each of these would play at the same time as one of those.
	for _, clash := range []OwnBlock{
		{Name: "Breakfast", Days: 1, Start: 8 * 60, Stop: 10 * 60, Order: OrderListed},   // Monday, with Mornings
		{Name: "Dawn", Days: 1, Start: 6 * 60, Stop: 7*60 + 1, Order: OrderListed},       // Monday, with Late from Sunday
		{Name: "Small hours", Days: 64, Start: 2 * 60, Stop: 3 * 60, Order: OrderListed}, // Sunday, with Late from Saturday
	} {
		if _, err := s.AddOwnBlock(ctx, id, clash, at); !errors.As(err, &pe) {
			t.Errorf("AddOwnBlock(%+v) = %v, want a clash", clash, err)
		}
	}
	// Back to back is not a clash: on Tuesday, Dawn ends as Mornings
	// starts.
	if _, err := s.AddOwnBlock(ctx, id, OwnBlock{Name: "Dawn", Days: 2, Start: 6 * 60, Stop: 7 * 60, Order: OrderListed}, at); err != nil {
		t.Errorf("a block that ends as another starts: %v", err)
	}

	if err := s.SetOwnBlockPicks(ctx, id, mornings, []OwnPick{{Kind: PickSeries, TitleID: titles["Coastline"]},
		{Kind: PickFilm, TitleID: titles["Long Field"]}}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnBlockPicks(ctx, id, 999, []OwnPick{{Kind: PickFilm, TitleID: titles["Long Field"]}}, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("picks of no block: %v", err)
	}
	if err := s.SetOwnBlockPicks(ctx, id, late, []OwnPick{{Kind: PickFilm, TitleID: titles["Provider Film"]}}, at); !errors.As(err, &pe) {
		t.Errorf("a provider's film in a block: %v", err)
	}
	if err := s.SetOwnOrder(ctx, id, OrderMixed, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnOrder(ctx, id, "random", at); !errors.As(err, &pe) {
		t.Errorf("an order that is none: %v", err)
	}

	c, err := s.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Order != OrderMixed || len(c.Picks) != 1 || c.PickCount != 1 || len(c.Blocks) != 3 {
		t.Fatalf("the channel: %+v", c)
	}
	b := c.Blocks[1] // by the time they start: Dawn, Mornings, Late
	if b.ID != mornings || b.Name != "Mornings" || b.Days != weekdays || b.Start != 420 || b.Stop != 540 || b.OnTime ||
		b.Order != OrderShuffled || b.PickCount != 2 || len(b.Picks) != 2 || b.Picks[0].Name != "Coastline" {
		t.Errorf("Mornings: %+v", b)
	}
	if b := c.Blocks[2]; b.ID != late || !b.OnTime || b.Order != OrderMixed || len(b.Picks) != 0 {
		t.Errorf("Late: %+v", b)
	}
	lists, err := s.OwnLists(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if lists.Order != OrderMixed || len(lists.Items) != 1 || len(lists.Blocks) != 3 || len(lists.Blocks[1].Items) != 4 ||
		len(lists.All()) != 5 {
		t.Errorf("the lists: %+v", lists)
	}
	if srcs, err := s.OwnSources(ctx, id); err != nil || len(srcs) != 1 {
		t.Errorf("the sources of every list: %v, %v", srcs, err)
	}

	// Changing a block keeps its picks; a change that would clash is
	// refused.
	b.Name, b.Start, b.Stop, b.OnTime = "Breakfast", 6*60, 10*60, true
	if err := s.ChangeOwnBlock(ctx, id, b, at); !errors.As(err, &pe) {
		t.Errorf("a change into a clash: %v", err)
	}
	b.Start = 7 * 60
	if err := s.ChangeOwnBlock(ctx, id, b, at); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.OwnChannel(ctx, id); c.Blocks[1].Name != "Breakfast" || c.Blocks[1].Stop != 600 || !c.Blocks[1].OnTime ||
		len(c.Blocks[1].Picks) != 2 {
		t.Errorf("after the change: %+v", c.Blocks[1])
	}
	b.ID = 999
	if err := s.ChangeOwnBlock(ctx, id, b, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("changing no block: %v", err)
	}

	// Its programmes keep their lists and rounds; the last of each list
	// stays when old ones go, while its block stays.
	if err := s.AddOwnProgrammes(ctx, id, []OwnProgramme{
		{Start: at, Stop: at.Add(time.Hour), TitleID: titles["Long Field"], Name: "Long Field", List: mornings, Round: 3, Item: 1},
		{Start: at.Add(time.Hour), Stop: at.Add(2 * time.Hour), TitleID: titles["Quiet Harbour"], Name: "Quiet Harbour", Round: 2},
		{Start: at.Add(2 * time.Hour), Stop: at.Add(3 * time.Hour), TitleID: titles["Quiet Harbour"], Name: "Quiet Harbour", Round: 3},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneOwnProgrammes(ctx, at.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	places, err := s.OwnPlaces(ctx, id)
	if err != nil || len(places) != 2 || places[mornings].Round != 3 || places[mornings].Item != 1 ||
		places[0].Round != 3 || !places[0].Start.Equal(at.Add(2*time.Hour)) {
		t.Errorf("the places after a prune: %+v, %v", places, err)
	}
	// A removed block takes its picks with it, and its last programme
	// goes at the next prune.
	if err := s.RemoveOwnBlock(ctx, id, mornings, at.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveOwnBlock(ctx, id, mornings, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing it again: %v", err)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM own_channel_picks WHERE block = ?", mornings).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d picks of the removed block, %v", n, err)
	}
	if err := s.PruneOwnProgrammes(ctx, at.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if places, err := s.OwnPlaces(ctx, id); err != nil || len(places) != 1 {
		t.Errorf("the places once the block is removed: %+v, %v", places, err)
	}

	// A removed channel takes its blocks with it.
	if err := s.RemoveOwnChannel(ctx, id, at); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("SELECT count(*) FROM own_blocks").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d blocks left, %v", n, err)
	}
}

func TestOwnLaidAt(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	id, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: OwnRate24}, at)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.OwnLaidAt(ctx, id); !v.IsZero() || err != nil {
		t.Errorf("before any layout: %v, %v", v, err)
	}
	if err := s.SetOwnLaidAt(ctx, id, at); err != nil {
		t.Fatal(err)
	}
	if v, err := s.OwnLaidAt(ctx, id); !v.Equal(at) || err != nil {
		t.Errorf("after one: %v, %v", v, err)
	}
	if _, err := s.OwnLaidAt(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("of no channel: %v", err)
	}
}
