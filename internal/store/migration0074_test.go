// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

// TestMigration0074LibraryAhead checks that an upgrade reads no portal ahead
// until somebody picks a category of it, and keeps what boxes read of its
// films (D204).
func TestMigration0074LibraryAhead(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:73])
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers)
			VALUES (3, 'main', 'stalker', 'portal.example', 1, 1, 43200, 'playlist')`,
		`INSERT INTO library_reads (source_id, kind, generation, read_at, tried_at, titles) VALUES (3, 'movie', 1, '2026-12-04T03:00:00Z', '2026-12-04T03:00:00Z', 1)`,
		`INSERT INTO library_categories (id, source_id, kind, source_key, name, position, generation, total) VALUES (5, 3, 'movie', 'vod:1', 'Drama', 1, 1, 20)`,
		`INSERT INTO source_categories (source_id, kind, source_key, name, position, ticked, listed_at) VALUES (3, 'movie', 'vod:1', 'Drama', 1, 1, '2026-12-04T03:00:00Z')`,
		`INSERT INTO titles (id, source_id, kind, source_key, category_id, name, position, generation) VALUES (9, 3, 'movie', 'vod:1001', 5, 'A film', 1, 1)`,
		`INSERT INTO portal_pages (category_id, page, read_at) VALUES (5, 1, '2026-12-04T03:00:00Z')`,
	} {
		if _, err := old.db.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	old.Close()

	s := openTest(t, path)
	if ids, err := s.AheadSources(ctx); err != nil || len(ids) != 0 {
		t.Errorf("read ahead: %v, %v", ids, err)
	}
	at, whole, err := s.PortalPageReadAt(ctx, 5, 1)
	if err != nil || !whole || !at.Equal(time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("its page: %v %v, %v", at, whole, err)
	}
	if titles, err := s.PortalTitles(ctx, 5, 0, 14); err != nil || len(titles) != 1 || titles[0].ID != 9 {
		t.Errorf("its films %+v, %v", titles, err)
	}
	if n, err := s.PickAhead(ctx, 3, KindMovie, map[string]bool{"vod:1": true}); err != nil || n != 1 {
		t.Errorf("picked %d, %v", n, err)
	}
	if ids, err := s.AheadSources(ctx); err != nil || len(ids) != 1 || ids[0] != 3 {
		t.Errorf("once one is picked: %v, %v", ids, err)
	}
	if n, err := s.AheadCounts(ctx, 3); err != nil || n != (AheadCounts{Picked: 1, Categories: 1, Titles: 1, Pages: 2}) {
		t.Errorf("counts %+v, %v", n, err)
	}
}
