// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
)

// TestMigration0060ReferenceIndexes upgrades a database of schema 59 with
// what a profile watched and with channels numbered in their groups, and
// checks that they stay as they were, and that what refers to a film or to a
// group still goes with it, or lets go of it.
func TestMigration0060ReferenceIndexes(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:59])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 59 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '');
		INSERT INTO channels (id, source_id, identity_key, name, stream_url, position, listed_at)
			VALUES (40, 3, 'id:1', 'Alpha', 'http://streams.example/1', 1, '2026-12-04T03:00:00Z'),
			       (41, 3, 'id:2', 'Bravo', 'http://streams.example/2', 2, '2026-12-04T03:00:00Z'),
			       (42, 3, 'id:3', 'Charlie', 'http://streams.example/3', 3, '2026-12-04T03:00:00Z');
		INSERT INTO lineup_groups (id, lineup_id, name) VALUES (50, 1, 'News'), (51, 1, 'Sport');
		INSERT INTO lineup_entries (id, lineup_id, channel_id, number, pinned, numbered_in)
			VALUES (60, 1, 40, 100, 0, 50), (61, 1, 41, 200, 0, 51), (62, 1, 42, 1, 0, NULL);
		INSERT INTO titles (id, source_id, kind, source_key, name, position, generation)
			VALUES (100, 3, 'movie', 'a', 'A Film', 1, 1), (101, 3, 'movie', 'b', 'Another Film', 2, 1);
		INSERT INTO progress (profile_id, title_id, position, duration, watched_at)
			SELECT id, 100, 60, 5400, 1796000000 FROM profiles LIMIT 1;
		INSERT INTO progress (profile_id, title_id, position, duration, watched_at)
			SELECT id, 101, 90, 5400, 1796000100 FROM profiles LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 60 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	check := func(when string, watched, numbered int) {
		t.Helper()
		var w, n int
		if err := s.db.QueryRow(`
			SELECT (SELECT count(*) FROM progress WHERE duration = 5400 AND position = CASE title_id WHEN 100 THEN 60 ELSE 90 END),
				(SELECT count(*) FROM lineup_entries WHERE numbered_in = CASE channel_id WHEN 40 THEN 50 ELSE 51 END)`).Scan(&w, &n); err != nil {
			t.Fatal(err)
		}
		if w != watched || n != numbered {
			t.Errorf("%s: %d films watched and %d channels numbered in their groups, want %d and %d", when, w, n, watched, numbered)
		}
	}
	check("after the upgrade", 2, 2)
	if _, err := s.db.Exec("DELETE FROM titles WHERE id = 100; DELETE FROM lineup_groups WHERE id = 51"); err != nil {
		t.Fatal(err)
	}
	check("without a film and a group", 1, 1)
	var entries int
	if err := s.db.QueryRow("SELECT count(*) FROM lineup_entries WHERE number IN (1, 100, 200)").Scan(&entries); err != nil || entries != 3 {
		t.Errorf("%d channels keep their numbers, %v; want 3", entries, err)
	}
}
