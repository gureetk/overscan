// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/source"
)

// Old recordings can make room for new ones once recordings take all the
// room that they may (D199): those that somebody watched to the end first,
// and the oldest of them first.

// settingRecordingsFull says what happens when recordings take all their
// room: RecordingsFullWatched or RecordingsFullOldest; RecordingsFullStop
// until it is set.
const settingRecordingsFull = "recordings_full"

// What happens when recordings take all the room that they may.
const (
	// RecordingsFullStop records nothing more until there is room.
	RecordingsFullStop = "stop"
	// RecordingsFullWatched deletes the oldest that somebody has watched.
	RecordingsFullWatched = "watched"
	// RecordingsFullOldest deletes those too that nobody has watched, once
	// none that somebody has is left.
	RecordingsFullOldest = "oldest"
)

// RecordingsFull returns what happens when recordings take all their room.
func (s *Store) RecordingsFull(ctx context.Context) (string, error) {
	v, _, err := s.setting(ctx, settingRecordingsFull)
	if v != RecordingsFullWatched && v != RecordingsFullOldest {
		v = RecordingsFullStop
	}
	return v, err
}

// SetRecordingsFull sets what happens when recordings take all their room.
func (s *Store) SetRecordingsFull(ctx context.Context, v string) error {
	if v != RecordingsFullStop && v != RecordingsFullWatched && v != RecordingsFullOldest {
		return fmt.Errorf("store: recordings that take all their room: %q is not one of the choices", v)
	}
	return s.setSetting(ctx, settingRecordingsFull, v)
}

// KeepRecording sets whether a recording is kept when others are deleted to
// make room.
func (s *Store) KeepRecording(ctx context.Context, id int64, keep bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE recordings SET keep = ? WHERE id = ?`, keep, id)
	if err != nil {
		return fmt.Errorf("store: keep recording %d: %w", id, err)
	}
	return mustAffect(res)
}

// watchingNow is how long after a box last said how far a viewer is in a
// recording it counts as being watched.
const watchingNow = 15 * time.Minute

// recordingViewed is an SQL condition that holds for the recording r where
// somebody's progress p in it fits the first %s. The folder source that reads
// the recordings, one of the second %s, lists a recording's file as a film,
// or as an episode of a series if its programme's name says so.
const recordingViewed = `(EXISTS (SELECT 1 FROM titles t JOIN progress p ON p.title_id = t.id AND p.episode_id = 0
		WHERE t.source_id IN (%[2]s) AND t.kind = 'movie' AND t.source_key = r.file AND %[1]s)
	OR EXISTS (SELECT 1 FROM episodes e JOIN titles t ON t.id = e.title_id JOIN progress p ON p.title_id = t.id AND p.episode_id = e.id
		WHERE t.source_id IN (%[2]s) AND t.kind = 'series' AND e.source_key = r.file AND %[1]s))`

// recordingIn is an SQL condition that holds for a recording r with a file
// in the folder ?. One made before the store kept its folder is in the one
// that there is (schema 30).
const recordingIn = `r.file <> '' AND r.dir IN ('', ?)`

// folderReaders returns the IDs of the folder sources that read dir, with
// commas between them, or "NULL".
func (s *Store) folderReaders(ctx context.Context, dir string) (string, error) {
	sources, err := s.Sources(ctx)
	if err != nil {
		return "", err
	}
	var ids []string
	for _, src := range sources {
		if src.Type != source.TypeFolder {
			continue
		}
		// One whose settings cannot be read, for another key file, reads
		// nothing.
		if set, err := s.SourceSettings(ctx, src.ID); err == nil && filepath.Clean(set.URL) == filepath.Clean(dir) {
			ids = append(ids, strconv.FormatInt(src.ID, 10))
		}
	}
	if len(ids) == 0 {
		return "NULL", nil
	}
	return strings.Join(ids, ", "), nil
}

// WatchedRecordings returns the IDs of the recordings in the folder dir that
// somebody has watched to the end.
func (s *Store) WatchedRecordings(ctx context.Context, dir string) (map[int64]bool, error) {
	readers, err := s.folderReaders(ctx, dir)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id FROM recordings r
		WHERE `+recordingIn+` AND `+fmt.Sprintf(recordingViewed, "p.finished = 1", readers), dir)
	if err != nil {
		return nil, fmt.Errorf("store: the recordings watched: %w", err)
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: the recordings watched: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SpareRecording is a recording that may be deleted to make room.
type SpareRecording struct {
	Recording
	Watched bool // somebody watched it to the end
}

// SpareRecordings returns the recordings that may be deleted to make room in
// the folder dir, as full, one of the values of RecordingsFull, has it, in
// the order in which they go. One that is kept, or that somebody watches at
// now, is not among them.
func (s *Store) SpareRecordings(ctx context.Context, dir, full string, now time.Time) ([]SpareRecording, error) {
	if full == RecordingsFullStop {
		return nil, nil
	}
	readers, err := s.folderReaders(ctx, dir)
	if err != nil {
		return nil, err
	}
	watching := now.Add(-watchingNow).Unix()
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (
			SELECT `+recordingColumns+`, `+fmt.Sprintf(recordingViewed, "p.finished = 1", readers)+` AS seen FROM recordings r
			WHERE `+recordingIn+` AND state IN (?, ?) AND keep = 0
				AND NOT `+fmt.Sprintf(recordingViewed, "p.finished = 0 AND p.watched_at > ?", readers)+`
		) WHERE seen OR ? ORDER BY seen DESC, start, id`,
		dir, RecordingDone, RecordingFailed, watching, watching, full == RecordingsFullOldest)
	if err != nil {
		return nil, fmt.Errorf("store: recordings that can go: %w", err)
	}
	defer rows.Close()
	var out []SpareRecording
	for rows.Next() {
		var r SpareRecording
		if r.Recording, err = scanRecording(rows, &r.Watched); err != nil {
			return nil, fmt.Errorf("store: recordings that can go: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// goneFor is how long the recordings deleted to make room are named.
const goneFor = 30 * 24 * time.Hour

// GoneRecording is a recording that was deleted to make room.
type GoneRecording struct {
	Channel, Title string
	Start          time.Time
	Watched        bool
	At             time.Time // when it was deleted
}

// RecordingGone forgets a recording whose file was deleted to make room, and
// notes that it went.
func (s *Store) RecordingGone(ctx context.Context, r SpareRecording, at time.Time) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM recordings WHERE id = ?`, r.ID)
		if err != nil {
			return err
		}
		if err := mustAffect(res); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO recordings_gone (channel, title, start, watched, gone_at) VALUES (?, ?, ?, ?, ?)`,
			r.Channel, r.Title, r.Start.Unix(), r.Watched, at.Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recordings_gone WHERE gone_at < ?`, at.Add(-goneFor).Unix()); err != nil {
			return err
		}
		return untieEpisodes(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("store: recording %d, deleted to make room: %w", r.ID, err)
	}
	return nil
}

// GoneRecordings returns the recordings that were deleted to make room in
// the last month, the last one first, at most limit of them.
func (s *Store) GoneRecordings(ctx context.Context, now time.Time, limit int) ([]GoneRecording, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT channel, title, start, watched, gone_at FROM recordings_gone
		WHERE gone_at >= ? ORDER BY gone_at DESC, id DESC LIMIT ?`, now.Add(-goneFor).Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: recordings deleted to make room: %w", err)
	}
	defer rows.Close()
	var out []GoneRecording
	for rows.Next() {
		var g GoneRecording
		var start, at int64
		if err := rows.Scan(&g.Channel, &g.Title, &start, &g.Watched, &at); err != nil {
			return nil, fmt.Errorf("store: recordings deleted to make room: %w", err)
		}
		g.Start, g.At = time.Unix(start, 0), time.Unix(at, 0)
		out = append(out, g)
	}
	return out, rows.Err()
}
