// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestMigration0062OnePoster upgrades a database of schema 61 with titles
// whose posters are missing, do not load, are placeholders and come from
// TMDB, and checks that what was kept of each is as it was, and that each is
// shown with the poster that reading its source again would give it (D179).
func TestMigration0062OnePoster(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:61])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 61 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', ''),
			       (4, 'one', 'stalker', 'portal.example', 1, 1, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', ''),
			       (5, 'two', 'folder', '', 1, 0, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '');
		INSERT INTO picture_checks (source_id, address, checked_at)
			VALUES (3, 'http://img.example/broken.jpg', '2026-12-04T03:00:00Z')`)
	const none, tmdb = "http://img.example/none.jpg", "https://image.tmdb.org/t/p/w500/a.jpg"
	for i, tc := range []struct {
		source                      int
		name, poster, details, fill string
		shown                       string
	}{
		{3, "its own", "http://img.example/a.jpg", "http://img.example/a-big.jpg", "", "http://img.example/a.jpg"},
		{3, "none", "", "", "", ""},
		{3, "its details'", "", "http://img.example/b.jpg", "", "http://img.example/b.jpg"},
		{3, "its details' before TMDB's", "", "http://img.example/c.jpg", tmdb, "http://img.example/c.jpg"},
		{3, "TMDB's", "", "", tmdb, tmdb},
		{3, "does not load", "http://img.example/broken.jpg", "", "", "http://img.example/broken.jpg"},
		{3, "does not load, with TMDB's", "http://img.example/broken.jpg", "", tmdb, tmdb},
		{3, "a placeholder with its details'", none, "http://img.example/d.jpg", "", "http://img.example/d.jpg"},
		{3, "a placeholder with TMDB's", none, none, tmdb, tmdb},
		{4, "a portal's, whose details repeat what was shown", "", tmdb, "", ""},
		{5, "a folder's", "http://img.example/broken.jpg", "folder:e.jpg", "", "http://img.example/broken.jpg"},
		{5, "a folder's, from its details", "", "folder:f.jpg", "", "folder:f.jpg"},
	} {
		details := any(nil)
		if tc.details != "" {
			details = fmt.Sprintf(`{"plot":"Made up.","poster":%q}`, tc.details)
		}
		exec(`INSERT INTO titles (id, source_id, kind, source_key, name, year, poster, details, details_at, poster_fill, file, position, generation)
			VALUES (?, ?, 'movie', ?, ?, 2020, ?, ?, '2026-12-04T03:00:00Z', ?, ?, ?, 1)`,
			100+i, tc.source, fmt.Sprint(i), tc.name, tc.poster, details, tc.fill, tc.shown, i+1)
	}
	for i := range SharedPicture {
		for _, src := range []int{3, 4, 5} {
			shown := map[int]string{5: none}[src]
			exec(`INSERT INTO titles (source_id, kind, source_key, name, poster, file, position, generation)
				VALUES (?, 'movie', ?, ?, ?, ?, ?, 1)`, src, fmt.Sprintf("shared-%d", i), fmt.Sprintf("Shared %d", i), none, shown, 100+i)
		}
	}
	was := rowsOf(t, old, "titles")
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 62 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	// file holds the poster that each is to be shown with.
	check := func(when string) {
		t.Helper()
		rows, err := s.db.Query("SELECT source_id, name, file, poster_shown FROM titles")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var src int
			var name, want, shown string
			if err := rows.Scan(&src, &name, &want, &shown); err != nil {
				t.Fatal(err)
			}
			if shown != want {
				t.Errorf("%s, source %d, %s: shown with %q, want %q", when, src, name, shown, want)
			}
			n++
		}
		if n != len(was) {
			t.Errorf("%s: %d titles, want %d", when, n, len(was))
		}
	}
	check("upgraded")
	is := rowsOf(t, s, "titles")
	for id, row := range was {
		for column, value := range row {
			if is[id][column] != value {
				t.Errorf("title %d has %s %q, had %q", id, column, is[id][column], value)
			}
		}
	}
	for _, src := range []int64{3, 4, 5} {
		if err := settlePosters(ctx, s.db, settleKindSQL, src, KindMovie); err != nil {
			t.Fatal(err)
		}
	}
	check("settled")
	// A film of the ten that share a placeholder gets its own.
	if err := s.PictureLoads(ctx, 3, "http://img.example/broken.jpg"); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := s.db.QueryRow("SELECT id FROM titles WHERE source_id = 3 AND name = 'Shared 4'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMovieDetails(ctx, id, TitleDetails{Poster: "http://img.example/g.jpg"}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if ti, err := s.Title(ctx, id); err != nil || ti.Poster != "http://img.example/g.jpg" {
		t.Errorf("once opened: %q, %v", ti.Poster, err)
	}
}
