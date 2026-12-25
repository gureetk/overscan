// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"
)

// rowsOf returns every row of a table, by its ID, as its columns' names and
// values.
func rowsOf(t *testing.T, s *Store, table string) map[int64]map[string]string {
	t.Helper()
	rows, err := s.db.Query("SELECT * FROM " + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]map[string]string{}
	for rows.Next() {
		values, dest := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		row := map[string]string{}
		var id int64
		for i, c := range columns {
			row[c] = fmt.Sprintf("%T %v", values[i], values[i])
			if c == "id" {
				id = values[i].(int64)
			}
		}
		out[id] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestMigration0061LastingIDs upgrades a database of schema 60 with films, a
// series and its episodes, and a lineup, every column of them set, and all
// that refers to them, and checks that every row, its ID and what refers to
// it are as they were; and that the ID of one that goes is then never given
// to another (D178).
func TestMigration0061LastingIDs(t *testing.T) {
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
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', ''),
			       (4, 'own', 'own', '', 1, 0, 43200, 'playlist', 0, 0, NULL, '');
		INSERT INTO accounts (id, name, lineup_id) VALUES (8, 'two', 1);
		INSERT INTO devices (id, mac, state, account_id) VALUES (9, '00:1A:79:00:00:01', 'approved', 8);

		INSERT INTO channels (id, source_id, identity_key, name, stream_url, position, listed_at)
			VALUES (40, 3, 'id:1', 'Alpha', 'live/1.ts', 1, '2026-12-04T03:00:00Z'),
			       (41, 3, 'id:2', 'Bravo', 'live/2.ts', 2, '2026-12-04T03:00:00Z'),
			       (42, 3, 'id:3', 'Charlie', 'live/3.ts', 3, '2026-12-04T03:00:00Z');
		INSERT INTO lineup_groups (id, lineup_id, name) VALUES (50, 1, 'News'), (51, 1, 'Sport');
		INSERT INTO lineup_entries (id, lineup_id, channel_id, number, pinned, name, group_id, hidden, locked, rule_hidden,
				rule_name, rule_group_id, rule_logo, rule_pinned, rule_guide_id, rule_guide_shift, numbered_in, logo)
			VALUES (60, 1, 40, 100, 1, 'Alpha One', 50, 0, 1, 1, 'Alpha Two', 51, 'http://logos.example/a.png', 1, 41, 60, 50,
					'http://logos.example/b.png'),
			       (62, 1, 41, 7, 0, NULL, NULL, NULL, 0, NULL, NULL, NULL, NULL, 0, NULL, NULL, NULL, ''),
			       (65, 1, 42, NULL, 0, NULL, NULL, NULL, 0, NULL, NULL, NULL, NULL, 0, NULL, NULL, NULL, NULL);
		INSERT INTO favourites (profile_id, entry_id, added_at)
			SELECT id, 65, '2026-12-04T03:00:00Z' FROM profiles WHERE account_id = 8;
		INSERT INTO watched (device_id, entry_id, watched_at) VALUES (9, 60, 1796000000);
		INSERT INTO lineup_entry_backups (entry_id, position, channel_id) VALUES (60, 1, 42);
		INSERT INTO lineup_entry_rule_backups (entry_id, position, channel_id) VALUES (62, 1, 42);

		INSERT INTO library_reads (source_id, kind, generation, read_at, tried_at, titles)
			VALUES (3, 'movie', 5, '2026-12-04T03:00:00Z', '2026-12-04T03:00:00Z', 2);
		INSERT INTO library_categories (id, source_id, kind, source_key, name, position, generation)
			VALUES (70, 3, 'movie', '7', 'Drama', 1, 5), (71, 3, 'series', '8', 'Shows', 1, 2);
		INSERT INTO titles (id, source_id, kind, source_key, category_id, name, year, rating, poster, container, added_at, summary,
				position, generation, missing_since, details, details_at, file, hidden, locked, adult, poster_fill,
				backdrop_fill, transcode, folded)
			VALUES (100, 3, 'movie', 'a', 70, 'Café', 2020, 75, 'http://pictures.example/a.jpg', 'mkv', 1796000000,
					'{"plot":"Made up."}', 1, 5, NULL, '{"poster":"http://pictures.example/b.jpg"}', '2026-12-04T03:00:00Z',
					'/parts/1', 1, 1, 1, 'https://image.tmdb.org/a.jpg', 'https://image.tmdb.org/b.jpg', 'never', 'cafe'),
			       (104, 3, 'series', 'b', 71, 'A Series', 0, 0, '', '', 0, '{}', 1, 2, NULL, NULL, NULL, '', 0, 0, 0, '', '',
					NULL, ''),
			       (107, 3, 'movie', 'c', NULL, 'Another Film', 0, 0, '', '', 0, '{}', 2, 4, '2026-12-03T03:00:00Z', NULL,
					NULL, '', 0, 0, 0, '', '', NULL, '');
		INSERT INTO episodes (id, title_id, source_key, season, number, name, container, duration, plot, picture, position,
				missing_since, file)
			VALUES (200, 104, 'e1', 1, 1, 'The First', 'mkv', 2700, 'Made up.', 'http://pictures.example/e1.jpg', 1, NULL, '/parts/2'),
			       (203, 104, 'e2', 1, 2, '', '', 0, '', '', 2, '2026-12-03T03:00:00Z', '');
		INSERT INTO progress (profile_id, title_id, episode_id, position, duration, watched_at)
			SELECT id, 107, 0, 60, 5400, 1796000000 FROM profiles WHERE account_id = 8;
		INSERT INTO progress (profile_id, title_id, episode_id, position, duration, watched_at)
			SELECT id, 104, 200, 90, 2700, 1796000100 FROM profiles WHERE account_id = 8;
		INSERT INTO media (title_id, episode_id, info, read_at) VALUES (100, 0, '{}', 1796000000), (104, 200, '{}', 1796000000),
			(104, 203, '{}', 1796000000);
		INSERT INTO own_channels (id, name, profile, position, created_at, changed_at)
			VALUES (80, 'All Night', 'h264-720p', 1, '2026-12-04T03:00:00Z', '2026-12-04T03:00:00Z');
		INSERT INTO own_channel_picks (channel_id, block, position, kind, title_id, episode_id)
			VALUES (80, 0, 1, 'film', 100, NULL), (80, 0, 2, 'episode', NULL, 200)`); err != nil {
		t.Fatal(err)
	}
	tables := []string{"titles", "episodes", "lineup_entries"}
	was := map[string]map[int64]map[string]string{}
	for _, table := range tables {
		was[table] = rowsOf(t, old, table)
	}
	references := func(s *Store) int {
		t.Helper()
		var n int
		if err := s.db.QueryRow(`
			SELECT (SELECT count(*) FROM favourites WHERE entry_id = 65) + (SELECT count(*) FROM watched WHERE entry_id = 60)
				+ (SELECT count(*) FROM lineup_entry_backups WHERE entry_id = 60)
				+ (SELECT count(*) FROM lineup_entry_rule_backups WHERE entry_id = 62)
				+ (SELECT count(*) FROM progress WHERE title_id = 107 AND position = 60 OR episode_id = 200 AND position = 90)
				+ (SELECT count(*) FROM media) + (SELECT count(*) FROM own_channel_picks)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	referred := references(old)
	if referred != 11 {
		t.Fatalf("%d rows refer to them before the upgrade, want 11", referred)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 61 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	for _, table := range tables {
		is := rowsOf(t, s, table)
		if got, want := slices.Sorted(maps.Keys(is)), slices.Sorted(maps.Keys(was[table])); !slices.Equal(got, want) {
			t.Errorf("%s has IDs %v, had %v", table, got, want)
		}
		for id, row := range was[table] {
			for column, value := range row {
				if is[id][column] != value {
					t.Errorf("%s %d has %s %q, had %q", table, id, column, is[id][column], value)
				}
			}
		}
	}
	if n := references(s); n != referred {
		t.Errorf("%d rows refer to them, want %d", n, referred)
	}

	// Each table's last row goes, with what refers to it, and a new one
	// gets an ID that none had.
	if _, err := s.db.Exec(`
		DELETE FROM titles WHERE id = 107;
		DELETE FROM episodes WHERE id = 203;
		DELETE FROM lineup_entries WHERE id = 65;
		INSERT INTO titles (source_id, kind, source_key, name, position, generation) VALUES (3, 'movie', 'd', 'A New Film', 3, 5);
		INSERT INTO episodes (title_id, source_key, season, number, position) VALUES (104, 'e3', 1, 3, 3);
		INSERT INTO lineup_entries (lineup_id, channel_id) VALUES (1, 42)`); err != nil {
		t.Fatal(err)
	}
	if n := references(s); n != referred-3 {
		t.Errorf("%d rows refer to them without the last of each, want %d: a film's progress, an episode's media and a favourite go",
			n, referred-3)
	}
	for table, want := range map[string]int64{"titles": 108, "episodes": 204, "lineup_entries": 66} {
		if got := slices.Max(slices.Collect(maps.Keys(rowsOf(t, s, table)))); got != want {
			t.Errorf("the new row of %s has ID %d, want %d", table, got, want)
		}
	}
}

// TestIDsAreNotReused checks that a film, a series, an episode and a channel
// that come once others have gone for good get IDs that none had before, and
// that reading a list again takes no IDs for what it holds already (D178).
func TestIDsAreNotReused(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, newPath(t))
	src, err := s.AddSource(ctx, xtreamSource("main"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	film := func(key string) LibraryTitle { return LibraryTitle{Key: key, Name: "Film " + key} }
	read := func(titles ...LibraryTitle) map[string]int64 {
		t.Helper()
		if _, err := s.ApplyLibrary(ctx, src, KindMovie, nil, titles, at); err != nil {
			t.Fatal(err)
		}
		return titleIDs(t, s)
	}
	first := read(film("a"), film("b"), film("c"))
	for range 3 {
		if again := read(film("a"), film("b"), film("c")); !maps.Equal(first, again) {
			t.Fatalf("a read of the same list gives %v, had %v", again, first)
		}
	}
	at = at.Add(24 * time.Hour)
	read(film("a"), film("b"))
	at = at.Add(LibraryGrace + time.Hour)
	last := first["Film c"]
	if ids := read(film("a"), film("b"), film("d")); ids["Film d"] != last+1 {
		t.Errorf("a new film has ID %d, want %d, the one after the last film's, which has gone: %v", ids["Film d"], last+1, ids)
	}

	// A series' episodes likewise.
	if _, err := s.ApplyLibrary(ctx, src, KindSeries, nil, []LibraryTitle{{Key: "s", Name: "Series"}}, at); err != nil {
		t.Fatal(err)
	}
	series := titleIDs(t, s)["Series"]
	open := func(keys ...string) map[string]int64 {
		t.Helper()
		var episodes []LibraryEpisode
		for i, key := range keys {
			episodes = append(episodes, LibraryEpisode{Key: key, Season: 1, Number: i + 1, Name: key})
		}
		if err := s.SetSeriesDetails(ctx, series, TitleDetails{}, episodes, at); err != nil {
			t.Fatal(err)
		}
		list, err := s.Episodes(ctx, series)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]int64{}
		for _, e := range list {
			ids[e.Name] = e.ID
		}
		return ids
	}
	had := open("one", "two")
	for range 3 {
		if again := open("one", "two"); !maps.Equal(had, again) {
			t.Fatalf("the same episodes have IDs %v, had %v", again, had)
		}
	}
	open("one")
	at = at.Add(LibraryGrace + time.Hour)
	if ids := open("one", "three"); ids["three"] != had["two"]+1 {
		t.Errorf("a new episode has ID %d, want %d, the one after the last episode's, which has gone", ids["three"], had["two"]+1)
	}

	// A source that goes takes its films, its series and its channels with
	// it, and the next source's get none of their IDs.
	channel := func(name string) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO channels (source_id, identity_key, name, stream_url, position, listed_at)
				VALUES (?, 'id:1', ?, 'live/1.ts', 1, '2026-12-04T03:00:00Z')`, src, name); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("INSERT INTO lineup_entries (lineup_id, channel_id, number) SELECT 1, id, 1 FROM channels"); err != nil {
			t.Fatal(err)
		}
	}
	channel("Alpha")
	highest := func(table string) (id int64) {
		t.Helper()
		if err := s.db.QueryRow("SELECT max(id) FROM " + table).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	title, entry := highest("titles"), highest("lineup_entries")
	if err := s.DeleteSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if src, err = s.AddSource(ctx, xtreamSource("one")); err != nil {
		t.Fatal(err)
	}
	if ids := read(film("x")); ids["Film x"] <= title {
		t.Errorf("the next source's film has ID %d, want more than %d", ids["Film x"], title)
	}
	channel("Bravo")
	if id := highest("lineup_entries"); id <= entry {
		t.Errorf("the next source's channel has ID %d, want more than %d", id, entry)
	}
}

// TestPortalIDsAreNotTaken checks that reading a page of a portal's films
// again takes no IDs for those that it holds already (D178).
func TestPortalIDsAreNotTaken(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, newPath(t))
	src, err := s.AddSource(ctx, portalSource("main"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	if err := s.ApplyPortalCategories(ctx, src, KindMovie, []LibraryCategory{{Key: "1", Name: "Drama"}}, at); err != nil {
		t.Fatal(err)
	}
	var category int64
	if err := s.db.QueryRow("SELECT id FROM library_categories").Scan(&category); err != nil {
		t.Fatal(err)
	}
	page := func(keys ...string) map[string]int64 {
		t.Helper()
		var items []PortalItem
		for _, key := range keys {
			items = append(items, PortalItem{Kind: KindMovie, Title: LibraryTitle{Key: key, Name: "Film " + key}})
		}
		if err := s.ApplyPortalPage(ctx, category, 1, items, len(items), at); err != nil {
			t.Fatal(err)
		}
		return titleIDs(t, s)
	}
	first := page("a", "b")
	for range 3 {
		if again := page("a", "b"); !maps.Equal(first, again) {
			t.Fatalf("the same page gives %v, had %v", again, first)
		}
	}
	if ids := page("a", "b", "c"); ids["Film c"] != first["Film b"]+1 {
		t.Errorf("a new film has ID %d, want %d", ids["Film c"], first["Film b"]+1)
	}
}
