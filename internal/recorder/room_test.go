// SPDX-License-Identifier: AGPL-3.0-or-later

package recorder

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// made makes a recording that ended long ago, with a file of the given size
// that takes no room on the disk.
func made(t *testing.T, r *Recorder, st *store.Store, entry int64, title string, ago time.Duration, size int64) store.Recording {
	t.Helper()
	start := time.Now().Add(-ago)
	rec := schedule(t, st, entry, title, start, start.Add(time.Hour))
	if err := os.MkdirAll(r.Dir(), 0o750); err != nil {
		t.Fatal(err)
	}
	name := title + ".ts"
	f, err := os.Create(filepath.Join(r.Dir(), name))
	if err == nil {
		err = f.Truncate(size)
		_ = f.Close()
	}
	if err == nil {
		err = st.SetRecordingState(context.Background(), rec.ID, store.RecordingDone, r.Dir(), name, size, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestOldRecordingsMakeRoom(t *testing.T) {
	r, st, entry := newRecorder(t, &fakeHub{})
	ctx := context.Background()
	oldest := made(t, r, st, entry, "Oldest", 50*time.Hour, 400<<20)
	kept := made(t, r, st, entry, "Kept", 40*time.Hour, 200<<20)
	next := made(t, r, st, entry, "Next", 30*time.Hour, 300<<20)
	last := made(t, r, st, entry, "Last", 20*time.Hour, 200<<20)
	if err := st.KeepRecording(ctx, kept.ID, true); err != nil {
		t.Fatal(err)
	}
	var changed atomic.Int32
	r.OnChange(func() { changed.Add(1) })
	record := func(title string) store.Recording {
		t.Helper()
		now := time.Now()
		return schedule(t, st, entry, title, now.Add(-time.Second), now.Add(time.Hour))
	}

	// 1,100 MB take all of 1 GB, and nothing goes until somebody says so.
	first := record("First")
	r.Check(ctx)
	if got := waitState(t, st, first.ID, store.RecordingFailed); got.Error != "the recordings folder is full" {
		t.Errorf("in a full folder: %+v", got)
	}
	if err := st.SetRecordingsFull(ctx, store.RecordingsFullWatched); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // the store keeps whole seconds, and a channel one recording for each
	second := record("Second")
	r.Check(ctx)
	waitState(t, st, second.ID, store.RecordingFailed) // nobody watched any
	if n := changed.Load(); n != 0 {
		t.Errorf("%d changes before anything went", n)
	}

	// The oldest goes, which leaves room enough.
	if err := st.SetRecordingsFull(ctx, store.RecordingsFullOldest); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	third := record("Third")
	r.Check(ctx)
	waitState(t, st, third.ID, store.RecordingRecording)
	there := func(rec store.Recording) bool {
		_, err := os.Stat(filepath.Join(r.Dir(), rec.Title+".ts"))
		_, serr := st.RecordingByID(ctx, rec.ID)
		if (err == nil) != (serr == nil) {
			t.Errorf("%s: its file %v, its record %v", rec.Title, err, serr)
		}
		return err == nil
	}
	if there(oldest) || !there(kept) || !there(next) || !there(last) {
		t.Error("another than the oldest went")
	}
	if n := changed.Load(); n != 1 {
		t.Errorf("%d changes, want 1", n)
	}
	time.Sleep(50 * time.Millisecond)
	r.Cancel(third.ID)
	waitState(t, st, third.ID, store.RecordingDone)

	// A recording under way makes room as it needs it, but not of itself,
	// or of the one that is kept.
	grown := made(t, r, st, entry, "Grown", 10*time.Hour, 600<<20)
	left, err := r.fileFor(ctx, nil, gigabyte, 0).left()
	if err != nil || left < headroom {
		t.Errorf("left %d, %v", left, err)
	}
	if there(next) || there(last) || !there(kept) {
		t.Error("the next ones did not go, or the kept one did")
	}
	gone, err := st.GoneRecordings(ctx, time.Now(), 10)
	if err != nil || len(gone) == 0 || gone[len(gone)-1].Title != "Oldest" {
		t.Errorf("gone %+v, %v", gone, err)
	}
	_ = grown

	// One whose file somebody deleted frees nothing, and stays listed.
	lost := made(t, r, st, entry, "Lost", 60*time.Hour, 10)
	if err := os.Remove(filepath.Join(r.Dir(), "Lost.ts")); err != nil {
		t.Fatal(err)
	}
	made(t, r, st, entry, "Large", 5*time.Hour, 900<<20)
	if used, err := r.makeRoom(ctx, gigabyte); err != nil || used+headroom > gigabyte {
		t.Errorf("used %d, %v", used, err)
	}
	if _, err := st.RecordingByID(ctx, lost.ID); err != nil {
		t.Errorf("the one without a file: %v", err)
	}
}
