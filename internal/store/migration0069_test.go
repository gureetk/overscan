// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

// TestMigration0069SourceChanges upgrades a database of schema 68 with a
// source and the reads of its films, and checks that they stay as they are,
// that no change of either is known yet, and that the next read that finds
// one says so (D191).
func TestMigration0069SourceChanges(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:68])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers, short_name, refreshed_at)
			VALUES (7, 'one', 'xtream', 'provider.example', 1, 2, 21600, 'playlist', 'ON', '2026-12-20T10:00:00Z');
		INSERT INTO channels (id, source_id, identity_key, name, stream_url, position, listed_at)
			VALUES (1, 7, 'a', 'Alpha', '', 1, '2026-12-20T10:00:00Z'), (2, 7, 'b', 'Bravo', '', 2, '2026-12-20T10:00:00Z');
		INSERT INTO library_reads (source_id, kind, generation, read_at, tried_at, titles)
			VALUES (7, 'movie', 3, '2026-12-20T11:00:00Z', '2026-12-20T11:00:00Z', 1);
		INSERT INTO titles (source_id, kind, source_key, name, folded, position, generation)
			VALUES (7, 'movie', '5001', 'The Long Field', 'the long field', 1, 3);`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	src, err := s.Source(ctx, 7)
	if err != nil || src.Name != "one" || src.ShortName != "ON" || src.MaxConnections != 2 || src.Channels != 2 || src.RefreshedAt.IsZero() ||
		src.Changed != (ListChange{}) {
		t.Errorf("the source after the upgrade: %+v, %v", src, err)
	}
	reads, err := s.LibraryReads(ctx)
	if err != nil || len(reads) != 1 || reads[0].Titles != 1 || reads[0].ReadAt.IsZero() || reads[0].Changed != (ListChange{}) {
		t.Errorf("the reads after the upgrade: %+v, %v", reads, err)
	}

	at := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)
	apply(t, s, 7, at, []CatalogChannel{{IdentityKey: "a", Name: "Alpha", StreamURL: "http://streams.example/a"}})
	if src, err = s.Source(ctx, 7); err != nil || src.Changed != (ListChange{At: at, Gone: 1}) {
		t.Errorf("after a read: %+v, %v", src.Changed, err)
	}
}
