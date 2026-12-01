// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
)

// TestMigration0056OwnChannels upgrades a database of schema 55 with
// sources of every kind, set as a household sets them, with channels in
// the lineup, an account that uses only some sources, and films, and
// checks that the rebuilt sources keep every setting and every row that
// names them, and that no built-in source appears until the household
// makes a channel of its own (D115, D157).
func TestMigration0056OwnChannels(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:55])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 55 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	old.UseKey(secrets.NewRandomBox())
	ids := addSources(t, old, xtreamSource("main"), testSource("one", 2, "provider"))
	den, err := old.AddSource(ctx, source.Settings{Name: "den", Type: source.TypeJellyfin, URL: "http://jellyfin.example:8096",
		Password: "0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if _, err := old.ApplyCatalog(ctx, ids["one"], []CatalogChannel{
		{IdentityKey: "a", Name: "Channel A", Number: 5, Category: "News", StreamURL: "http://provider.example/a.ts"},
		{IdentityKey: "b", Name: "Channel B", Category: "News", StreamURL: "http://provider.example/b.ts"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ApplyLibrary(ctx, den, KindMovie, []LibraryCategory{{Key: "lib1", Name: "Films"}}, []LibraryTitle{
		{Key: "f1", Category: "lib1", Name: "Quiet Harbour", Container: "mkv"},
	}, at); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`
		UPDATE sources SET enabled = 0, max_connections = 3, user_agent = 'TestPlayer/1.0', refresh_seconds = 3600,
			numbers = 'provider', new_categories_hidden = 1, refreshed_at = '2026-12-04T10:00:00Z', refresh_error = 'slow',
			account_status = 'Active', account_expires = '2027-01-01T00:00:00Z', account_connections = 2,
			account_time_zone = 'Europe/London', catchup_zone = 'UTC', public_only = 1, guide_logos = 'first'
		WHERE name = 'main'`,
		`INSERT INTO accounts (id, name, lineup_id, username, max_streams) VALUES (5, 'family', 1, 'family', 2)`,
		`INSERT INTO account_sources (account_id, source_id) SELECT 5, id FROM sources WHERE name IN ('main', 'den')`,
	} {
		if _, err := old.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	const columns = `id, name, type, host, enabled, max_connections, user_agent, refresh_seconds, numbers, new_categories_hidden,
		refreshed_at, refresh_error, created_at, account_status, account_expires, account_connections, account_time_zone,
		catchup_zone, public_only, guide_logos`
	table := func(s *Store, q string, n int) [][]any {
		rows, err := s.db.QueryContext(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out [][]any
		for rows.Next() {
			row := make([]any, n)
			ptrs := make([]any, n)
			for i := range row {
				ptrs[i] = &row[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out = append(out, row)
		}
		return out
	}
	sources := func(s *Store) [][]any { return table(s, "SELECT "+columns+" FROM sources ORDER BY id", 20) }
	named := func(s *Store) [][]any {
		return table(s, `SELECT (SELECT count(*) FROM channels), (SELECT count(*) FROM lineup_entries),
			(SELECT count(*) FROM source_secrets), (SELECT count(*) FROM titles), (SELECT count(*) FROM library_categories),
			(SELECT group_concat(source_id) FROM (SELECT source_id FROM account_sources ORDER BY source_id))`, 6)
	}
	beforeSources, beforeNamed := sources(old), named(old)
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 56 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	if after := sources(s); !reflect.DeepEqual(after, beforeSources) {
		t.Errorf("the sources changed:\n%v\n%v", after, beforeSources)
	}
	if after := named(s); !reflect.DeepEqual(after, beforeNamed) {
		t.Errorf("what names the sources changed:\n%v\n%v", after, beforeNamed)
	}
	if _, ok, err := s.OwnSource(ctx); ok || err != nil {
		t.Errorf("a built-in source after the upgrade: %v, %v", ok, err)
	}
	if list, err := s.OwnChannels(ctx); err != nil || len(list) != 0 {
		t.Errorf("own channels after the upgrade: %v, %v", list, err)
	}
	lineup, err := s.LineupChannels(ctx, DefaultLineupID)
	if err != nil || len(lineup) != 2 || lineup[0].Name != "Channel A" || lineup[0].Number != 5 {
		t.Errorf("the lineup after the upgrade: %+v, %v", lineup, err)
	}

	// The type takes own, once.
	if _, err := s.AddOwnChannel(ctx, OwnChannel{Name: "Films", Profile: "h264-720p", Rate: OwnRate24}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sources (name, type) VALUES ('second', 'own')`); err == nil {
		t.Error("a second built-in source was made")
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sources (name, type) VALUES ('other', 'tuner')`); err == nil {
		t.Error("a source of an unknown type was made")
	}
}
