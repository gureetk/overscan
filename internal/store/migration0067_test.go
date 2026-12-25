// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"overscan.gureet.ca/internal/rules"
)

// TestMigration0067GroupSettings upgrades a database of schema 66 with a
// rule and a name set by hand, and checks that no lineup, group or source
// says anything of names and failover yet, so that devices see the same,
// after the next read too, and that settings can be given (D186).
func TestMigration0067GroupSettings(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:66])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 66 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error, guide_logos)
			VALUES (3, 'main', 'm3u', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '', 'none');
		INSERT INTO categories (id, source_id, kind, name, position) VALUES (30, 3, 'live', 'News', 1);
		INSERT INTO channels (id, source_id, identity_key, name, category_id, stream_url, position, listed_at)
			VALUES (40, 3, 'a', 'UK | Alpha', 30, 'http://streams.example/1', 1, '2026-12-04T03:00:00Z'),
			       (41, 3, 'b', 'UK | Bravo', 30, 'http://streams.example/2', 2, '2026-12-04T03:00:00Z');
		INSERT INTO lineup_groups (id, lineup_id, name, hidden) VALUES (50, 1, 'News', 0);
		INSERT INTO lineup_categories (lineup_id, source_id, category, group_id) VALUES (1, 3, 'News', 50);
		INSERT INTO lineup_entries (id, lineup_id, channel_id, number, name) VALUES (60, 1, 40, 1, 'Our Alpha');
		INSERT INTO lineup_entries (id, lineup_id, channel_id, number, rule_name) VALUES (61, 1, 41, 2, 'Bravo by rule');
		INSERT INTO lineup_rules (lineup_id, position, spec)
			VALUES (1, 1, '{"match":{"name":"*Bravo"},"action":"rename","name":"Bravo by rule"}');`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 67 {
		t.Fatalf("the schema after the upgrade: %d", v)
	}
	want := []string{"1 Our Alpha News", "2 Bravo by rule News"}
	check := func(when string) {
		t.Helper()
		if got := shownIn(t, s, DefaultLineupID); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: devices see %q, want %q", when, got, want)
		}
	}
	check("after the upgrade")
	if src, err := s.Source(ctx, 3); err != nil || src.ShortName != "" {
		t.Errorf("the source's short name: %q, %v", src.ShortName, err)
	}
	if ls, err := s.Lineups(ctx); err != nil || len(ls) != 1 || ls[0].Settings != (GroupSettings{}) {
		t.Errorf("the lineup: %+v, %v", ls, err)
	}
	if g := groupOf(t, s, "News"); g.Settings != (GroupSettings{}) {
		t.Errorf("the group's settings: %+v", g.Settings)
	}
	if _, err := s.ApplyCatalog(ctx, 3, []CatalogChannel{
		{IdentityKey: "a", Name: "UK | Alpha", Category: "News", StreamURL: "http://streams.example/1"},
		{IdentityKey: "b", Name: "UK | Bravo", Category: "News", StreamURL: "http://streams.example/2"},
		{IdentityKey: "c", Name: "UK | Charlie", Category: "News", StreamURL: "http://streams.example/3"},
	}, time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	want = append(want, "3 UK | Charlie News")
	check("after the next read")

	setGroup(t, s, DefaultLineupID, 50, GroupSettings{Names: &rules.Names{Remove: []string{"UK |"}, Prefix: true}})
	want = []string{"1 Our Alpha News", "2 main | Bravo by rule News", "3 main | Charlie News"}
	check("with settings")
}
