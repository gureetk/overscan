// SPDX-License-Identifier: AGPL-3.0-or-later

package recorder

import (
	"context"
	"errors"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Recordings that repeat (D194): a programme every week, or a whole series.
// The recorder looks at the guide for them as the server starts, each hour,
// and when one is asked for, and schedules what it finds.

const (
	// repeatEvery is how often it looks at the guide for them.
	repeatEvery = time.Hour
	// repeatAhead is how far ahead in the guide it looks.
	repeatAhead = 14 * 24 * time.Hour
	// mostRepeats is the most recordings to come that a repeat may have: a
	// channel that shows one series all day is not scheduled for a week.
	mostRepeats = 50
)

// Repeat schedules what the guide shows of the recordings that repeat, while
// recording is on.
func (r *Recorder) Repeat(ctx context.Context) error {
	repeats, err := r.store.RecordingRepeats(ctx, 0)
	if err != nil || len(repeats) == 0 {
		return err
	}
	gb, err := r.store.RecordingsCap(ctx)
	if err != nil || gb == 0 {
		return err
	}
	var errs []error
	now := r.now()
	for _, repeat := range repeats {
		errs = append(errs, r.repeat(ctx, repeat, now.Add(time.Second), now))
	}
	return errors.Join(errs...)
}

// RepeatFrom schedules what the guide shows of one repeat from a time on,
// which may be the start of a programme that is on now.
func (r *Recorder) RepeatFrom(ctx context.Context, repeat store.RecordingRepeat, from, now time.Time) error {
	if err := r.repeat(ctx, repeat, from, now); err != nil {
		return err
	}
	r.Wake()
	return nil
}

func (r *Recorder) repeat(ctx context.Context, repeat store.RecordingRepeat, from, now time.Time) error {
	entry, err := r.store.PlayableEntry(ctx, repeat.EntryID)
	if errors.Is(err, store.ErrNotFound) {
		// The channel is not in its lineup, for now or for good.
		return nil
	}
	if err != nil {
		return err
	}
	acct, err := r.store.Account(ctx, repeat.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	ps, err := r.store.EntryProgrammes(ctx, entry.LineupID, entry.EntryID, now, now.Add(repeatAhead))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	toCome, err := r.follow(ctx, repeat, ps, now)
	if err != nil {
		return err
	}
	known, err := r.store.RepeatEpisodes(ctx, repeat.ID)
	if err != nil {
		return err
	}
	for _, s := range repeat.Showings(ps, known, from, time.Local) {
		if toCome >= mostRepeats || acct.Ended(s.Start) {
			break
		}
		rec, err := r.store.ScheduleProgramme(ctx, store.Recording{AccountID: repeat.AccountID, EntryID: entry.EntryID, Channel: entry.Name,
			Title: s.Title, Start: s.Start, Stop: s.Stop, CreatedAt: now, RepeatID: repeat.ID}, now)
		if err != nil && !errors.Is(err, store.ErrRecorded) {
			return err
		}
		if err := r.store.RememberEpisode(ctx, repeat.ID, s.Episode, s.Start, rec.ID); err != nil {
			return err
		}
		if err == nil {
			toCome++
			r.log.Info("a recording that repeats is scheduled", "title", rec.Title, "channel", rec.Channel,
				"start", rec.Start.UTC().Format(time.DateTime))
		}
	}
	return nil
}

// follow has the recordings to come of a repeat follow the guide: one whose
// programme ends at another time now does too, and one whose programme is
// no longer on then is taken back, to be scheduled at its new time. Where
// the guide has nothing at that time, the recording stays. It returns how
// many are to come.
func (r *Recorder) follow(ctx context.Context, repeat store.RecordingRepeat, ps []store.Programme, now time.Time) (int, error) {
	recs, err := r.store.RepeatScheduled(ctx, repeat.ID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, rec := range recs {
		n++
		if !begin(rec).After(now) {
			continue
		}
		var at *store.Programme
		other := false
		for i, p := range ps {
			if p.Start.Equal(rec.Start) && repeat.Takes(p, time.Local) {
				at = &ps[i]
				break
			}
			other = other || !p.Placeholder && p.Start.Before(rec.Stop) && p.Stop.After(rec.Start)
		}
		switch {
		case at != nil && (!at.Stop.Equal(rec.Stop) || at.Title != rec.Title):
			err = r.store.MoveRecording(ctx, rec.ID, at.Stop, at.Title)
		case at == nil && other:
			n--
			r.log.Info("the guide no longer has a recording that repeats at its time", "title", rec.Title, "channel", rec.Channel,
				"start", rec.Start.UTC().Format(time.DateTime))
			err = r.store.DropScheduled(ctx, rec.ID)
		}
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
