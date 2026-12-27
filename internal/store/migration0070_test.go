// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

// TestMigration0070RecordingRepeats upgrades a database of schema 69 with
// recordings in each state, and checks that they stay as they are, asked for
// by themselves, and that a repeat can be added (D194).
func TestMigration0070RecordingRepeats(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:69])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO recordings (id, account_id, device_id, entry_id, channel, title, start, stop, state, file, size, error, created_at, dir, until_stopped, timed)
		VALUES (3, 1, 2, 7, 'Alpha', 'News', 1000, 2000, 'done', 'News.ts', 5, '', 900, '/recordings', 0, 0),
			(4, 1, 0, 7, 'Alpha', 'Late', 3000, 4000, 'scheduled', '', 0, '', 900, '', 0, 1),
			(5, 1, 2, 8, 'Bravo', 'Rowing', 3000, 4000, 'failed', '', 0, 'its source would not play', 900, '', 1, 0);`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	got, err := s.Recordings(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	at := func(sec int64) time.Time { return time.Unix(sec, 0) }
	want := []Recording{
		{ID: 3, AccountID: 1, DeviceID: 2, EntryID: 7, Channel: "Alpha", Title: "News", Start: at(1000), Stop: at(2000), State: RecordingDone,
			File: "News.ts", Dir: "/recordings", Size: 5, CreatedAt: at(900)},
		{ID: 4, AccountID: 1, EntryID: 7, Channel: "Alpha", Title: "Late", Start: at(3000), Stop: at(4000), State: RecordingScheduled,
			CreatedAt: at(900), Timed: true},
		{ID: 5, AccountID: 1, DeviceID: 2, EntryID: 8, Channel: "Bravo", Title: "Rowing", Start: at(3000), Stop: at(4000), State: RecordingFailed,
			Error: "its source would not play", CreatedAt: at(900), UntilStopped: true},
	}
	if len(got) != len(want) {
		t.Fatalf("recordings after the upgrade: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("after the upgrade: %+v, not %+v", got[i], want[i])
		}
	}
	if repeats, err := s.RecordingRepeats(ctx, 0); err != nil || len(repeats) != 0 {
		t.Errorf("repeats after the upgrade: %+v, %v", repeats, err)
	}
	if _, err := s.AddRecordingRepeat(ctx, RecordingRepeat{AccountID: 1, EntryID: 7, Channel: "Alpha", Title: "News", Kind: RepeatSeries,
		CreatedAt: at(900)}); err != nil {
		t.Error(err)
	}
}
