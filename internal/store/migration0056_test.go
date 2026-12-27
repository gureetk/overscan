// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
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
	withLaterColumns(t, old, func() {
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
	})
	for _, q := range []string{`
		UPDATE sources SET enabled = 0, max_connections = 3, user_agent = 'TestPlayer/1.0', refresh_seconds = 3600,
			numbers = 'provider', new_categories_hidden = 1, refreshed_at = '2026-12-04T10:00:00Z', refresh_error = 'slow',
			account_status = 'Active', account_expires = '2027-01-01T00:00:00Z', account_connections = 2,
			account_time_zone = 'Europe/London', catchup_zone = 'UTC', public_only = 1, guide_logos = 'first'
		WHERE name = 'main'`,
		`INSERT INTO accounts (id, name, lineup_id, username, max_streams) VALUES (5, 'family', 1, 'family', 2)`,
		`INSERT INTO account_sources (account_id, source_id) SELECT 5, id FROM sources WHERE name IN ('main', 'den')`,
		// A row of each kind of thing that names a source, in the tables
		// that the catalog and the library do not fill themselves.
		`INSERT OR IGNORE INTO categories (source_id, kind, name, position) SELECT id, 'live', 'Sport', 9 FROM sources WHERE name = 'one'`,
		`INSERT OR IGNORE INTO lineup_groups (lineup_id, name) VALUES (1, 'Mine')`,
		`INSERT OR IGNORE INTO lineup_categories (lineup_id, source_id, category, group_id)
			SELECT 1, s.id, 'News', g.id FROM sources s, lineup_groups g WHERE s.name = 'one' AND g.name = 'Mine'`,
		`INSERT OR IGNORE INTO source_guides (source_id, generation, read_at, read_from, read_error, channels, programmes)
			SELECT id, 3, '2026-12-04T09:00:00Z', 'abc123', 'no guide today', 4, 40 FROM sources WHERE name = 'one'`,
		`INSERT OR IGNORE INTO programmes (source_id, generation, channel_id, start, stop, title, subtitle, description, category)
			SELECT c.source_id, 3, c.id, 1796378400, 1796382000, 'Evening News', 'Today', 'What happened.', 'News'
			FROM channels c JOIN sources s ON s.id = c.source_id WHERE s.name = 'one' AND c.name = 'Channel A'`,
		`INSERT OR IGNORE INTO library_reads (source_id, kind, generation, read_at, tried_at, read_error, titles)
			SELECT id, 'movie', 2, '2026-12-04T09:30:00Z', '2026-12-04T09:31:00Z', '', 1 FROM sources WHERE name = 'den'`,
		`INSERT OR IGNORE INTO tmdb_titles (source_id, kind, key, tmdb_id, details, checked_at)
			SELECT id, 'movie', 'f1', 603, '{"overview":"A film."}', 1796378400 FROM sources WHERE name = 'den'`,
		`INSERT OR IGNORE INTO source_categories (source_id, kind, source_key, name, position, items, ticked, listed_at)
			SELECT id, 'live', 'News', 'News', 1, 2, 1, '2026-12-04T10:00:00Z' FROM sources WHERE name = 'one'`,
		`INSERT OR IGNORE INTO source_category_choices (source_id, kind, only_ticked, tick_new, changed_at)
			SELECT id, 'live', 1, 0, '2026-12-04T10:00:00Z' FROM sources WHERE name = 'one'`,
		`INSERT OR IGNORE INTO picture_checks (source_id, address, checked_at)
			SELECT id, 'http://img.example/gone.jpg', '2026-12-04T10:00:00Z' FROM sources WHERE name = 'den'`,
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
	// Every table that names a source, as SQLite says: asked of the old
	// database, so that a table made later is not in the list, and one
	// made before that is covered without a change to this test.
	var naming []string
	for _, tb := range tablesOf(t, old) {
		for _, fk := range foreignKeysOf(t, old, tb) {
			if fk == "sources" {
				naming = append(naming, tb)
				break
			}
		}
	}
	if len(naming) < 14 {
		t.Fatalf("tables that name a source: %v", naming)
	}
	// Each is compared whole, with the columns that it had, and holds a row.
	names := map[string][]string{}
	for _, tb := range naming {
		names[tb] = columnsOf(t, old, tb)
	}
	named := func(s *Store) map[string][]string {
		out := map[string][]string{}
		for tb, cols := range names {
			var rows []string
			for _, row := range table(s, "SELECT "+strings.Join(cols, ", ")+" FROM "+tb, len(cols)) {
				rows = append(rows, fmt.Sprint(row))
			}
			slices.Sort(rows)
			out[tb] = rows
		}
		return out
	}
	beforeSources, beforeNamed := sources(old), named(old)
	for tb, rows := range beforeNamed {
		if len(rows) == 0 {
			t.Errorf("the test has no row in %s, which names a source", tb)
		}
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 56 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	if after := sources(s); !reflect.DeepEqual(after, beforeSources) {
		t.Errorf("the sources changed:\n%v\n%v", after, beforeSources)
	}
	// This is after the whole history of migrations, not after 0056 alone:
	// a later one that changes one of these tables would show here too.
	afterNamed := named(s)
	for tb, was := range beforeNamed {
		if now := afterNamed[tb]; !slices.Equal(now, was) {
			t.Errorf("%s changed:\n%v\n%v", tb, now, was)
		}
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

// tablesOf returns the names of the tables of s's database.
func tablesOf(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	return out
}

// foreignKeysOf returns the tables that table's foreign keys refer to.
func foreignKeysOf(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := s.db.Query("SELECT \"table\" FROM pragma_foreign_key_list(?)", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var to string
		if err := rows.Scan(&to); err != nil {
			t.Fatal(err)
		}
		out = append(out, to)
	}
	return out
}

// columnsOf returns the names of table's columns.
func columnsOf(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := s.db.Query("SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	return out
}
