// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestMigration0061LogoPacks upgrades a database of schema 60 whose channels
// take their logos in every way that they could: from their source, a rule,
// a hand, a guide of the household's own that fills a gap, one that comes
// first, their source's guide, and none, set by hand or for want of one. It
// checks that every logo stays as it was (D178), that the source's come
// first, and that a pack added then only fills the gap.
func TestMigration0061LogoPacks(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:60])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 60 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error, guide_logos)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '', 'fill');
		INSERT INTO channels (id, source_id, identity_key, name, stream_url, position, listed_at, logo, guide_icon)
			VALUES (40, 3, 'id:1', 'Alpha', 'http://streams.example/1', 1, '2026-12-04T03:00:00Z', 'http://logos.example/alpha.png', ''),
			       (41, 3, 'id:2', 'Bravo', 'http://streams.example/2', 2, '2026-12-04T03:00:00Z', 'http://logos.example/bravo.png', ''),
			       (42, 3, 'id:3', 'Charlie', 'http://streams.example/3', 3, '2026-12-04T03:00:00Z', 'http://logos.example/charlie.png', ''),
			       (43, 3, 'id:4', 'Delta', 'http://streams.example/4', 4, '2026-12-04T03:00:00Z', '', ''),
			       (44, 3, 'id:5', 'Echo', 'http://streams.example/5', 5, '2026-12-04T03:00:00Z', 'http://logos.example/echo.png', ''),
			       (45, 3, 'id:6', 'Foxtrot', 'http://streams.example/6', 6, '2026-12-04T03:00:00Z', 'http://logos.example/foxtrot.png', 'http://icons.example/foxtrot.png'),
			       (46, 3, 'id:7', 'Golf', 'http://streams.example/7', 7, '2026-12-04T03:00:00Z', 'http://logos.example/golf.png', ''),
			       (47, 3, 'id:8', 'Hotel', 'http://streams.example/8', 8, '2026-12-04T03:00:00Z', '', '');
		INSERT INTO lineup_entries (id, lineup_id, channel_id, number, pinned, rule_logo, logo)
			VALUES (60, 1, 40, 1, 0, NULL, NULL), (61, 1, 41, 2, 0, 'http://rules.example/bravo.png', NULL),
			       (62, 1, 42, 3, 0, NULL, 'http://hand.example/charlie.png'), (63, 1, 43, 4, 0, NULL, NULL),
			       (64, 1, 44, 5, 0, NULL, NULL), (65, 1, 45, 6, 0, NULL, NULL), (66, 1, 46, 7, 0, NULL, ''),
			       (67, 1, 47, 8, 0, NULL, NULL);
		INSERT INTO guides (id, name, address, host, position, added_at, logos)
			VALUES (7, 'fills', x'00', 'guide.example', 1, '2026-12-04T03:00:00Z', 'fill'),
			       (8, 'first', x'00', 'guide.example', 2, '2026-12-04T03:00:00Z', 'first');
		INSERT INTO guide_channels (id, guide_id, xmltv_id, names, icon, listed_at)
			VALUES (70, 7, 'delta.example', 'Delta', 'http://icons.example/delta.png', '2026-12-04T03:00:00Z'),
			       (71, 8, 'echo.example', 'Echo', 'http://icons.example/echo.png', '2026-12-04T03:00:00Z');
		INSERT INTO channel_guide_matches (channel_id, guide_channel_id, by_name) VALUES (43, 70, 1), (44, 71, 1);
		INSERT INTO logo_checks (address, loads, checked_at)
			VALUES ('http://logos.example/foxtrot.png', 0, '2026-12-04T03:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 61 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	want := map[string]string{"Alpha": "http://logos.example/alpha.png", "Bravo": "http://rules.example/bravo.png",
		"Charlie": "http://hand.example/charlie.png", "Delta": "http://icons.example/delta.png", "Echo": "http://icons.example/echo.png",
		"Foxtrot": "http://icons.example/foxtrot.png", "Golf": "", "Hotel": ""}
	check := func(when string) {
		t.Helper()
		cs, err := s.LineupChannels(ctx, DefaultLineupID)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, c := range cs {
			got[c.Name] = c.Logo
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: logos %v, want %v", when, got, want)
		}
	}
	check("after the upgrade")
	if from, err := s.LogoSource(ctx); err != nil || from != LogosFromSource {
		t.Errorf("logos come first from %q, %v", from, err)
	}
	if packs, err := s.LogoPacks(ctx); err != nil || len(packs) != 0 {
		t.Errorf("packs %+v, %v", packs, err)
	}

	id, err := s.AddLogoPack(ctx, "Made up", LogoPackFile{File: "a/pack.zip", Pictures: 8}, time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	var ms []LogoMatch
	for ch := int64(40); ch <= 47; ch++ {
		ms = append(ms, LogoMatch{ChannelID: ch, PackID: id, Address: "pack:1/00000001/a.png", How: LogoByName})
	}
	if _, err := s.SetLogoMatches(ctx, ms, nil); err != nil {
		t.Fatal(err)
	}
	want["Hotel"] = "pack:1/00000001/a.png"
	check("with a pack")

	for _, bad := range []string{
		"INSERT INTO logo_packs (name, file, bytes, pictures, position, added_at) VALUES ('', 'b', 1, 1, 2, 'x')",
		"INSERT INTO logo_pack_countries (pack_id, country) VALUES (1, 'gbr')",
		"UPDATE channel_logo_matches SET how = 'guess'",
		"UPDATE channel_logo_matches SET address = ''",
	} {
		if _, err := s.db.Exec(bad); err == nil {
			t.Errorf("allowed: %s", bad)
		}
	}
}
