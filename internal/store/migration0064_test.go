// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
)

// TestMigration0064PosterLookup checks that an upgrade leaves the lookup of
// posters off for every source, and no title looked up (D183).
func TestMigration0064PosterLookup(t *testing.T) {
	path := newPath(t)
	old, err := open(context.Background(), path, quiet(), migrations[:63])
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '')`,
		`INSERT INTO titles (id, source_id, kind, source_key, name, position, generation) VALUES (1, 3, 'movie', '1', 'A film', 1, 1)`,
	} {
		if _, err := old.db.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	old.Close()

	s := openTest(t, path)
	src, err := s.Source(context.Background(), 3)
	if err != nil || src.PosterLookup {
		t.Errorf("the source %+v, %v", src, err)
	}
	var asked int
	if err := s.db.QueryRow("SELECT count(looked_up_at) FROM titles").Scan(&asked); err != nil || asked != 0 {
		t.Errorf("%d titles looked up, %v", asked, err)
	}
}
