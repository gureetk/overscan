// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"testing"
)

// TestMigration0066SharedLogos upgrades a database of schema 65 in which
// many channels of a source share a logo, and a pack has another for them,
// and checks that each keeps the logo that it has (D185).
func TestMigration0066SharedLogos(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:65])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 65 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error, guide_logos)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '', 'none');
		INSERT INTO logo_packs (id, name, file, bytes, pictures, position, added_at)
			VALUES (1, 'Made up', 'x/pack.zip', 9, 20, 1, '2026-12-04T03:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2*SharedPicture; i++ {
		for _, q := range []string{`
			INSERT INTO channels (id, source_id, identity_key, name, stream_url, position, listed_at, logo)
				VALUES (?1, 3, 'id:' || ?1, 'Channel ' || ?1, 'http://streams.example/' || ?1, ?1, '2026-12-04T03:00:00Z', 'http://logos.example/one.png')`,
			`INSERT INTO lineup_entries (id, lineup_id, channel_id, number, pinned) VALUES (?1, 1, ?1, ?1, 0)`,
			`INSERT INTO channel_logo_matches (channel_id, pack_id, address, how) VALUES (?1, 1, 'pack:1/00000001/' || ?1 || '.png', 'name')`} {
			if _, err := old.db.Exec(q, i); err != nil {
				t.Fatal(err)
			}
		}
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 66 {
		t.Fatalf("the schema after the upgrade: %d", v)
	}
	cs, err := s.LineupChannels(ctx, DefaultLineupID)
	if err != nil || len(cs) != 2*SharedPicture {
		t.Fatalf("%d channels, %v", len(cs), err)
	}
	for _, c := range cs {
		if c.Logo != "http://logos.example/one.png" {
			t.Errorf("%s shows %q", c.Name, c.Logo)
		}
	}
	if err := s.SetLogoPlaceholders(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got, want := entryNamed(t, s, "Channel 7").Logo, fmt.Sprintf("pack:1/00000001/%d.png", 7); got != want {
		t.Errorf("with the switch on, a channel shows %q, want %q", got, want)
	}
}
