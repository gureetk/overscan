// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
)

// TestMigration0058OwnBlocks upgrades a database of schema 57 with a
// channel of the household's own, what it plays, its schedule and what it
// could play when it was laid out, and checks that they stay as they were:
// its picks are its main list's, which plays in the order listed, it has
// no blocks, and its programmes are of its main list's first round, so
// that its lists go on from where they were (D115, D163).
func TestMigration0058OwnBlocks(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:57])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 57 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	old.UseKey(secrets.NewRandomBox())
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles := oldOwnChannel(t, old, at)
	if _, err := old.db.Exec("UPDATE own_channels SET laid_with = 'abc' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 58 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	checkOldOwnChannel(t, s, titles, at)
	c, err := s.OwnChannel(ctx, 1)
	if err != nil || c.Order != OrderListed || len(c.Blocks) != 0 {
		t.Errorf("its order and blocks after the upgrade: %q, %+v, %v", c.Order, c.Blocks, err)
	}
	if v, err := s.OwnLaidWith(ctx, 1); v != "abc" || err != nil {
		t.Errorf("what it could play after the upgrade: %q, %v", v, err)
	}
	if v, err := s.OwnLaidAt(ctx, 1); !v.IsZero() || err != nil {
		t.Errorf("when it was laid out, after the upgrade: %v, %v", v, err)
	}
	items, err := s.OwnItems(ctx, 1)
	if err != nil || len(items) != 3 || items[0].Name != "Quiet Harbour" || items[1].Name != "Coastline S1 E1" {
		t.Errorf("its main list's items after the upgrade: %+v, %v", items, err)
	}
	places, err := s.OwnPlaces(ctx, 1)
	if p, ok := places[0]; err != nil || len(places) != 1 || !ok || p.List != 0 || p.Round != 0 || p.Name != "Quiet Harbour" {
		t.Errorf("its places after the upgrade: %+v, %v", places, err)
	}
	// It takes blocks once upgraded.
	b, err := s.AddOwnBlock(ctx, 1, OwnBlock{Name: "Mornings", Days: AllDays, Start: 7 * 60, Stop: 9 * 60, Order: OrderShuffled}, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnBlockPicks(ctx, 1, b, []OwnPick{{Kind: PickFilm, TitleID: titles["Long Field"]}}, at); err != nil {
		t.Fatal(err)
	}
	if c, err := s.OwnChannel(ctx, 1); err != nil || len(c.Blocks) != 1 || len(c.Blocks[0].Picks) != 1 || len(c.Picks) != 2 {
		t.Errorf("after a block is added: %+v, %v", c, err)
	}
}
