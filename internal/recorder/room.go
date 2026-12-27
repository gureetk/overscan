// SPDX-License-Identifier: AGPL-3.0-or-later

package recorder

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"overscan.gureet.ca/internal/store"
)

// headroom is how much room old recordings make for new ones at a time, so
// that several which are made at once have some until they look again.
const headroom = 4 * checkEvery

// makeRoom returns how much room the files in the recordings folder take.
// If that leaves less than headroom of limit, it first deletes the
// recordings that may go (D199), one after another, until it does not.
func (r *Recorder) makeRoom(ctx context.Context, limit int64) (int64, error) {
	r.room.Lock()
	used, gone, err := r.deleteSpare(ctx, limit)
	r.room.Unlock()
	if gone > 0 {
		r.Changed()
	}
	return used, err
}

func (r *Recorder) deleteSpare(ctx context.Context, limit int64) (used int64, gone int, err error) {
	used, err = folderSize(r.dir)
	if err != nil || used+headroom <= limit {
		return used, 0, err
	}
	full, err := r.store.RecordingsFull(ctx)
	var spare []store.SpareRecording
	if err == nil {
		spare, err = r.store.SpareRecordings(ctx, r.dir, full, r.now())
	}
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("cannot look for recordings that may go to make room", "error", err)
		}
		return used, 0, nil // the room is what it is
	}
	for _, rec := range spare {
		if used+headroom <= limit {
			break
		}
		path := filepath.Join(r.dir, filepath.Base(rec.File))
		size := sizeOf(path)
		if size == 0 {
			continue // somebody moved or deleted it: there is nothing to gain
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.log.Warn("cannot delete an old recording to make room", "title", rec.Title, "error", err)
			continue
		}
		used -= size
		gone++
		r.log.Info("deleted an old recording to make room", "title", rec.Title, "channel", rec.Channel, "watched", rec.Watched, "bytes", size)
		if err := r.store.RecordingGone(ctx, rec, r.now()); err != nil {
			r.log.Error("cannot note that a recording was deleted", "title", rec.Title, "error", err)
		}
	}
	return used, gone, nil
}
