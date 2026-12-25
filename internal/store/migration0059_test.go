// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

// withLaterColumns runs fill on a database of a schema before 59 with the
// columns that this build's writers of titles fill, and takes them away
// again.
func withLaterColumns(t *testing.T, s *Store, fill func()) {
	t.Helper()
	columns := [][3]string{
		{"titles", "folded", "TEXT NOT NULL DEFAULT ''"},
		{"titles", "poster_found", "TEXT NOT NULL DEFAULT ''"},
		{"titles", "poster_shown", "TEXT NOT NULL DEFAULT ''"},
		{"lineups", "names", "TEXT"}, {"lineups", "failover", "TEXT"},
		{"lineup_groups", "names", "TEXT"}, {"lineup_groups", "failover", "TEXT"},
	}
	for _, c := range columns {
		if _, err := s.db.Exec("ALTER TABLE " + c[0] + " ADD COLUMN " + c[1] + " " + c[2]); err != nil {
			t.Fatal(err)
		}
	}
	fill()
	for _, c := range columns {
		if _, err := s.db.Exec("ALTER TABLE " + c[0] + " DROP COLUMN " + c[1]); err != nil {
			t.Fatal(err)
		}
	}
}

// TestMigration0059FoldedNames upgrades a database of schema 58 with films,
// a source's guide and a guide of the household's own, and checks that they
// stay as they were, and that searches find those with names in other
// alphabets than plain a to z without anything being read again (D176).
func TestMigration0059FoldedNames(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:58])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 58 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'xtream', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '');
		INSERT INTO categories (id, source_id, kind, name, position) VALUES (30, 3, 'live', 'News', 1);
		INSERT INTO channels (id, source_id, identity_key, name, category_id, stream_url, position, listed_at)
			VALUES (40, 3, 'id:1', 'Alpha', 30, 'http://streams.example/1', 1, '2026-12-04T03:00:00Z'),
			       (41, 3, 'id:2', 'Bravo', 30, 'http://streams.example/2', 2, '2026-12-04T03:00:00Z');
		INSERT INTO lineup_groups (id, lineup_id, name) VALUES (50, 1, 'News');
		INSERT INTO lineup_categories (lineup_id, source_id, category, group_id) VALUES (1, 3, 'News', 50);
		INSERT INTO lineup_entries (id, lineup_id, channel_id, number, pinned) VALUES (60, 1, 40, 1, 0), (61, 1, 41, 2, 0);
		INSERT INTO source_guides (source_id, generation, read_at, read_from, channels, programmes)
			VALUES (3, 2, '2026-12-04T03:00:00Z', 'abc', 1, 6);
		INSERT INTO guides (id, name, address, host, position, added_at, generation, read_at, read_from, listed, channels, programmes)
			VALUES (7, 'extra', x'00', 'guide.example', 1, '2026-12-04T03:00:00Z', 4, '2026-12-04T03:00:00Z', 'def', 1, 1, 6);
		INSERT INTO guide_channels (id, guide_id, xmltv_id, names, listed_at, kept)
			VALUES (70, 7, 'bravo.example', 'Bravo', '2026-12-04T03:00:00Z', 1)`)
	stored := []string{"Plain Name"}
	for _, f := range foldedNames {
		stored = append(stored, f.name)
	}
	for i, name := range stored {
		start := at.Add(time.Duration(i) * time.Hour).Unix()
		exec(`INSERT INTO titles (id, source_id, kind, source_key, name, year, poster, position, generation)
			VALUES (?, 3, 'movie', ?, ?, 2020, 'http://pictures.example/a.jpg', ?, 1)`, 100+i, name, name, i+1)
		exec(`INSERT INTO programmes (source_id, generation, channel_id, start, stop, title, description)
			VALUES (3, 2, 40, ?, ? + 3600, ?, 'Made up.')`, start, start, name)
		exec(`INSERT INTO guide_programmes (guide_id, generation, channel_id, start, stop, title, description)
			VALUES (7, 4, 70, ?, ? + 3600, ?, 'Made up.')`, start, start, name)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 59 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	var kept int
	if err := s.db.QueryRow(`
		SELECT (SELECT count(*) FROM titles WHERE name = source_key AND id = 99 + position AND year = 2020
				AND poster = 'http://pictures.example/a.jpg')
			+ (SELECT count(*) FROM programmes WHERE channel_id = 40 AND generation = 2 AND stop = start + 3600 AND description = 'Made up.')
			+ (SELECT count(*) FROM guide_programmes WHERE channel_id = 70 AND generation = 4 AND stop = start + 3600
				AND description = 'Made up.')`).Scan(&kept); err != nil || kept != 3*len(stored) {
		t.Errorf("%d rows are as they were, %v; want %d", kept, err, 3*len(stored))
	}
	var plain int
	if err := s.db.QueryRow(`SELECT count(*) FROM titles WHERE folded = ''`).Scan(&plain); err != nil || plain != 1 {
		t.Errorf("%d names need no folding, %v; want one", plain, err)
	}
	checkFinds(t, "a search of the films", func(q string) ([]string, error) {
		rows, err := s.SearchTitles(ctx, q, 10, EverySource)
		return names(rows), err
	})
	programmes := func(q string) ([]string, error) {
		rows, err := s.SearchProgrammes(ctx, DefaultLineupID, q, at, at.Add(24*time.Hour), 10)
		return foundNames(rows, func(p EntryProgramme) string { return p.Title }), err
	}
	checkFinds(t, "a search of the source's guide", programmes)
	// The household's guide in place of it, on the other channel.
	if _, err := s.db.Exec(`DELETE FROM programmes; INSERT INTO channel_guide_matches (channel_id, guide_channel_id, by_name) VALUES (41, 70, 1)`); err != nil {
		t.Fatal(err)
	}
	checkFinds(t, "a search of the household's guide", programmes)
}
