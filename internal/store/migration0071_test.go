// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
)

// TestMigration0071RecordingsRoom upgrades a database of schema 70 with a
// recording, and checks that it stays as it is and that nothing goes to make
// room until somebody chooses so (D199).
func TestMigration0071RecordingsRoom(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:70])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO recordings (id, account_id, device_id, entry_id, channel, title, start, stop, state, file, size, error, created_at, dir, until_stopped, timed, repeat_id)
		VALUES (3, 1, 2, 7, 'Alpha', 'News', 1000, 2000, 'done', 'News.ts', 5, '', 900, '/recordings', 0, 0, 4)`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	got, err := s.RecordingByID(ctx, 3)
	if err != nil || got.Keep || got.Title != "News" || got.File != "News.ts" || got.RepeatID != 4 {
		t.Errorf("after the upgrade: %+v, %v", got, err)
	}
	if full, err := s.RecordingsFull(ctx); err != nil || full != RecordingsFullStop {
		t.Errorf("when full: %q, %v", full, err)
	}
}
