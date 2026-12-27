// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Recordings that repeat (D194, schema 70): a programme of a channel every
// week, or each time that it is on. The recorder schedules what the guide
// shows of them.

// The kinds of repeats.
const (
	RepeatWeekly = "weekly" // on a day of the week, at about a time
	RepeatSeries = "series" // each time that it is on
)

// RecordingRepeat is a programme to record again and again.
type RecordingRepeat struct {
	ID        int64
	AccountID int64
	EntryID   int64
	Channel   string // the channel's name when it was asked for
	Title     string // the programme's, as the guide had it
	Kind      string // RepeatWeekly or RepeatSeries
	Weekday   time.Weekday
	Minute    int // of the day, by the server's clock, for RepeatWeekly
	CreatedAt time.Time
}

const repeatColumns = `id, account_id, entry_id, channel, title, kind, weekday, minute, created_at`

func scanRepeat(row rowScanner) (RecordingRepeat, error) {
	var r RecordingRepeat
	var created int64
	err := row.Scan(&r.ID, &r.AccountID, &r.EntryID, &r.Channel, &r.Title, &r.Kind, &r.Weekday, &r.Minute, &created)
	r.CreatedAt = time.Unix(created, 0)
	return r, err
}

// AddRecordingRepeat adds a repeat and returns its ID.
func (s *Store) AddRecordingRepeat(ctx context.Context, r RecordingRepeat) (int64, error) {
	if r.Kind != RepeatWeekly && r.Kind != RepeatSeries || r.Weekday < 0 || r.Weekday > 6 || r.Minute < 0 || r.Minute >= 24*60 {
		return 0, fmt.Errorf("store: a repeat of %q on day %d at minute %d", r.Kind, r.Weekday, r.Minute)
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO recording_repeats (account_id, entry_id, channel, title, kind, weekday, minute, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.AccountID, r.EntryID, r.Channel, r.Title, r.Kind, int(r.Weekday), r.Minute, r.CreatedAt.Unix())
	if err != nil {
		return 0, fmt.Errorf("store: add a repeat: %w", err)
	}
	return res.LastInsertId()
}

// RecordingRepeats returns the repeats, by title, and those of the lineup
// entry given alone if it is not 0.
func (s *Store) RecordingRepeats(ctx context.Context, entryID int64) ([]RecordingRepeat, error) {
	var out []RecordingRepeat
	err := eachRow(ctx, s.db, `SELECT `+repeatColumns+` FROM recording_repeats WHERE ?1 = 0 OR entry_id = ?1
		ORDER BY title COLLATE NOCASE, id`, []any{entryID}, func(rows *sql.Rows) error {
		r, err := scanRepeat(rows)
		out = append(out, r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: the recordings that repeat: %w", err)
	}
	return out, nil
}

// RecordingRepeatByID returns a repeat, or ErrNotFound.
func (s *Store) RecordingRepeatByID(ctx context.Context, id int64) (RecordingRepeat, error) {
	r, err := scanRepeat(s.db.QueryRowContext(ctx, `SELECT `+repeatColumns+` FROM recording_repeats WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return RecordingRepeat{}, ErrNotFound
	}
	if err != nil {
		return RecordingRepeat{}, fmt.Errorf("store: repeat %d: %w", id, err)
	}
	return r, nil
}

// DeleteRecordingRepeat deletes a repeat, with the recordings that it
// scheduled and that have not begun; what it recorded stays. It returns how
// many recordings were called off.
func (s *Store) DeleteRecordingRepeat(ctx context.Context, id int64) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM recordings WHERE repeat_id = ? AND state = ?`, id, RecordingScheduled)
		if err != nil {
			return err
		}
		if n, err = rowsAffected(res); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE recordings SET repeat_id = 0 WHERE repeat_id = ?`, id); err != nil {
			return err
		}
		if res, err = tx.ExecContext(ctx, `DELETE FROM recording_repeats WHERE id = ?`, id); err != nil {
			return err
		}
		return mustAffect(res)
	})
	if errors.Is(err, ErrNotFound) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("store: delete repeat %d: %w", id, err)
	}
	return n, nil
}

// RepeatScheduled returns the recordings to come that a repeat scheduled, by
// start.
func (s *Store) RepeatScheduled(ctx context.Context, id int64) ([]Recording, error) {
	return s.repeatRecordings(ctx, `repeat_id = ?`, id)
}

// RepeatToCome returns the recordings to come of what a repeat takes, by
// start: those it scheduled, and those that somebody asked for by itself.
func (s *Store) RepeatToCome(ctx context.Context, id int64) ([]Recording, error) {
	return s.repeatRecordings(ctx, `id IN (SELECT recording_id FROM recording_repeat_episodes WHERE repeat_id = ?)`, id)
}

func (s *Store) repeatRecordings(ctx context.Context, where string, id int64) ([]Recording, error) {
	var out []Recording
	err := eachRow(ctx, s.db, `SELECT `+recordingColumns+` FROM recordings WHERE `+where+` AND state = ? ORDER BY start, id`,
		[]any{id, RecordingScheduled}, func(rows *sql.Rows) error {
			r, err := scanRecording(rows)
			out = append(out, r)
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("store: what repeat %d scheduled: %w", id, err)
	}
	return out, nil
}

// RepeatEpisodes returns the episodes, and the showings, that a repeat has
// scheduled so far, but for those whose recordings failed, with when each
// began.
func (s *Store) RepeatEpisodes(ctx context.Context, id int64) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	err := eachRow(ctx, s.db, `SELECT episode, start FROM recording_repeat_episodes WHERE repeat_id = ?`, []any{id}, func(rows *sql.Rows) error {
		var episode string
		var start int64
		err := rows.Scan(&episode, &start)
		out[episode] = time.Unix(start, 0)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: the episodes of repeat %d: %w", id, err)
	}
	return out, nil
}

// RememberEpisode notes that a repeat has taken an episode, or a showing,
// that begins at start, with the recording that was scheduled of it.
func (s *Store) RememberEpisode(ctx context.Context, repeatID int64, episode string, start time.Time, recordingID int64) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO recording_repeat_episodes (repeat_id, episode, recording_id, start) VALUES (?, ?, ?, ?)
		ON CONFLICT (repeat_id, episode) DO UPDATE SET recording_id = excluded.recording_id, start = excluded.start`,
		repeatID, episode, recordingID, start.Unix())
	if err != nil {
		return fmt.Errorf("store: an episode of repeat %d: %w", repeatID, err)
	}
	return nil
}

// MoveRecording changes when a recording to come stops, and its title, as
// the guide has them now.
func (s *Store) MoveRecording(ctx context.Context, id int64, stop time.Time, title string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE recordings SET stop = ?, title = ? WHERE id = ? AND state = ?`, stop.Unix(), title, id, RecordingScheduled)
	if err != nil {
		return fmt.Errorf("store: move recording %d: %w", id, err)
	}
	return nil
}

// DropScheduled takes back a recording that a repeat scheduled and that has
// not begun, since the guide no longer has its programme at that time, and
// with it that the episode was scheduled.
func (s *Store) DropScheduled(ctx context.Context, id int64) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM recordings WHERE id = ? AND repeat_id <> 0 AND state = ?`, id, RecordingScheduled)
		if err != nil {
			return err
		}
		if n, err := rowsAffected(res); err != nil || n == 0 {
			return err
		}
		return forgetEpisodes(ctx, tx, id)
	})
	if err != nil {
		return fmt.Errorf("store: take back recording %d: %w", id, err)
	}
	return nil
}

// forgetEpisodes forgets that a recording was made of an episode, so that
// the next showing of it is recorded.
func forgetEpisodes(ctx context.Context, db execer, recordingID int64) error {
	_, err := db.ExecContext(ctx, `DELETE FROM recording_repeat_episodes WHERE recording_id = ?`, recordingID)
	return err
}

// untieEpisodes unties the episodes from the recordings that are gone, whose
// IDs others may get.
func untieEpisodes(ctx context.Context, db execer) error {
	_, err := db.ExecContext(ctx, `UPDATE recording_repeat_episodes SET recording_id = 0
		WHERE recording_id <> 0 AND recording_id NOT IN (SELECT id FROM recordings)`)
	return err
}

// tidyEpisodes unties the episodes from the recordings that are gone, and
// forgets the showings that began before a time: they do not come back, as
// an episode does.
func tidyEpisodes(ctx context.Context, db execer, before time.Time) error {
	if err := untieEpisodes(ctx, db); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `DELETE FROM recording_repeat_episodes WHERE start < ? AND (episode LIKE 'at %' OR episode LIKE 'on %')`, before.Unix())
	return err
}
