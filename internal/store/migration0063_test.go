// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
)

// TestMigration0063LargerTMDBPosters upgrades a database of schema 62 and
// checks that the posters that TMDB gave are at their larger addresses, in
// what was kept of TMDB and on each title that shows one, and that no other
// address changed, not even a provider's own on TMDB's server.
func TestMigration0063LargerTMDBPosters(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:62])
	if err != nil {
		t.Fatal(err)
	}
	const small, large = "https://image.tmdb.org/t/p/w342/a.jpg", "https://image.tmdb.org/t/p/w500/a.jpg"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', ''),
			       (5, 'two', 'folder', '', 1, 0, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '')`)
	exec(`INSERT INTO titles (id, source_id, kind, source_key, name, poster, poster_found, poster_fill, backdrop_fill, poster_shown, position, generation) VALUES
			(1, 3, 'movie', '1', 'Shows TMDB''s', '', '', ?1, 'https://image.tmdb.org/t/p/w1280/b.jpg', ?1, 1, 1),
			(2, 3, 'movie', '2', 'Shows its own again', 'http://img.example/2.jpg', '', ?1, '', 'http://img.example/2.jpg', 2, 1),
			(3, 3, 'movie', '3', 'Its own on TMDB', ?1, '', '', '', ?1, 3, 1),
			(4, 3, 'movie', '4', 'Its details'' on TMDB', '', ?1, '', '', ?1, 4, 1),
			(5, 5, 'movie', '5', 'In a folder', '', ?1, '', '', ?1, 5, 1),
			(6, 5, 'movie', '6', 'In a folder, with a picture', 'local:1:a.jpg', ?1, '', '', 'local:1:a.jpg', 6, 1)`, small)
	exec(`INSERT INTO tmdb_titles (source_id, kind, key, tmdb_id, details, checked_at) VALUES
			(3, 'movie', '1', 11, '{"details":{"poster":"' || ?1 || '","backdrop":"https://image.tmdb.org/t/p/w1280/b.jpg"}}', 1796000000),
			(3, 'movie', '9', 0, '{}', 1796000000)`, small)
	old.Close()

	s := openTest(t, path)
	rows := rowsOf(t, s, "titles")
	for id, want := range map[int64]map[string]string{
		1: {"poster_fill": large, "poster_shown": large, "backdrop_fill": "https://image.tmdb.org/t/p/w1280/b.jpg"},
		2: {"poster_fill": large, "poster_shown": "http://img.example/2.jpg", "poster": "http://img.example/2.jpg"},
		3: {"poster": small, "poster_shown": small},
		4: {"poster_found": small, "poster_shown": small},
		5: {"poster_found": large, "poster_shown": large},
		6: {"poster_found": large, "poster_shown": "local:1:a.jpg"},
	} {
		for column, value := range want {
			if got := rows[id][column]; got != "string "+value {
				t.Errorf("title %d has %s %q, want %q", id, column, got, value)
			}
		}
	}
	var details string
	var at int64
	if err := s.db.QueryRow(`SELECT details, checked_at FROM tmdb_titles WHERE key = '1'`).Scan(&details, &at); err != nil {
		t.Fatal(err)
	}
	if want := `{"details":{"poster":"` + large + `","backdrop":"https://image.tmdb.org/t/p/w1280/b.jpg"}}`; details != want || at != 1796000000 {
		t.Errorf("kept of TMDB: %s, checked at %d; want %s", details, at, want)
	}
}
