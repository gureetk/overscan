// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"
)

// episodes lists what a repeat has in mind.
func (s *Store) episodes(t *testing.T, id int64) []string {
	t.Helper()
	known, err := s.RepeatEpisodes(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(known))
}

// TestRecordingRepeats adds repeats, and checks what they keep in mind as
// their recordings are made, fail, are called off, and are deleted (D194).
func TestRecordingRepeats(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC)
	add := func(title, kind string, entry int64) int64 {
		t.Helper()
		id, err := st.AddRecordingRepeat(ctx, RecordingRepeat{AccountID: 1, EntryID: entry, Channel: "Alpha", Title: title, Kind: kind,
			Weekday: time.Friday, Minute: 20 * 60, CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	rowing, news := add("Rowing", RepeatSeries, 7), add("News", RepeatWeekly, 8)
	for _, bad := range []RecordingRepeat{{Kind: "daily"}, {Kind: RepeatWeekly, Weekday: 7}, {Kind: RepeatWeekly, Minute: 24 * 60}} {
		bad.AccountID = 1
		if _, err := st.AddRecordingRepeat(ctx, bad); err == nil {
			t.Errorf("added %+v", bad)
		}
	}
	if all, err := st.RecordingRepeats(ctx, 0); err != nil || len(all) != 2 || all[0].ID != news || all[1].ID != rowing {
		t.Errorf("repeats %+v, %v", all, err)
	}
	if of, err := st.RecordingRepeats(ctx, 7); err != nil || len(of) != 1 || of[0].ID != rowing {
		t.Errorf("of a channel %+v, %v", of, err)
	}
	if one, err := st.RecordingRepeatByID(ctx, news); err != nil || one != (RecordingRepeat{ID: news, AccountID: 1, EntryID: 8, Channel: "Alpha",
		Title: "News", Kind: RepeatWeekly, Weekday: time.Friday, Minute: 20 * 60, CreatedAt: at.Local()}) {
		t.Errorf("one %+v, %v", one, err)
	}
	if _, err := st.RecordingRepeatByID(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("none: %v", err)
	}

	take := func(episode string, start time.Time) Recording {
		t.Helper()
		rec, err := st.ScheduleProgramme(ctx, Recording{AccountID: 1, EntryID: 7, Channel: "Alpha", Title: "Rowing", Start: start,
			Stop: start.Add(time.Hour), CreatedAt: at, RepeatID: rowing}, at)
		if err == nil {
			err = st.RememberEpisode(ctx, rowing, episode, start, rec.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	day := 24 * time.Hour
	one, two, three, four, five := take("s1e1", at.Add(-40*day)), take("s1e2", at.Add(day)), take("s1e3", at.Add(2*day)),
		take("at 2026-10-01T20:00:00Z", at.Add(-39*day)), take("s1e5", at.Add(3*day))
	// The account's own are counted without them.
	if _, err := st.ScheduleRecording(ctx, Recording{AccountID: 1, EntryID: 9, Channel: "Charlie", Title: "Late", Start: at, Stop: at.Add(time.Hour), CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.UpcomingRecordings(ctx, 1); err != nil || n != 1 {
		t.Errorf("the account's own to come: %d, %v", n, err)
	}
	set := func(rec Recording, state, file, why string) {
		t.Helper()
		if err := st.SetRecordingState(ctx, rec.ID, state, "", file, 0, why); err != nil {
			t.Fatal(err)
		}
	}
	// One made and deleted, and one called off, are not taken again; one that
	// failed is.
	set(one, RecordingDone, "one.ts", "")
	if err := st.DeleteRecording(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteRecording(ctx, one.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
	set(two, RecordingCancelled, "", "")
	set(three, RecordingFailed, "", "its source would not play")
	set(four, RecordingCancelled, "", "")
	if got, want := st.episodes(t, rowing), []string{"at 2026-10-01T20:00:00Z", "s1e1", "s1e2", "s1e5"}; !slices.Equal(got, want) {
		t.Errorf("episodes %q, not %q", got, want)
	}
	if n, err := st.PruneRecordings(ctx, at.Add(-30*day)); err != nil || n != 1 {
		t.Errorf("pruned %d, %v", n, err)
	}
	if got, want := st.episodes(t, rowing), []string{"s1e1", "s1e2", "s1e5"}; !slices.Equal(got, want) {
		t.Errorf("episodes after a while %q, not %q", got, want)
	}

	// The guide moves the last one's end, and then the whole of it.
	if err := st.MoveRecording(ctx, five.ID, five.Stop.Add(time.Minute), "Rowing: the final"); err != nil {
		t.Fatal(err)
	}
	if list, err := st.RepeatScheduled(ctx, rowing); err != nil || len(list) != 1 || list[0].Title != "Rowing: the final" ||
		!list[0].Stop.Equal(five.Stop.Add(time.Minute)) || list[0].RepeatID != rowing {
		t.Errorf("to come %+v, %v", list, err)
	}
	// What it takes and somebody asked for is to come too.
	asked, err := st.ScheduleRecording(ctx, Recording{AccountID: 1, EntryID: 7, Channel: "Alpha", Title: "Rowing", Start: at.Add(6 * day),
		Stop: at.Add(6*day + time.Hour), CreatedAt: at})
	if err == nil {
		err = st.RememberEpisode(ctx, rowing, "at 2026-12-10T20:00:00Z", asked.Start, asked.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
	if list, err := st.RepeatToCome(ctx, rowing); err != nil || len(list) != 2 || list[0].ID != five.ID || list[1].ID != asked.ID {
		t.Errorf("to come with that one %+v, %v", list, err)
	}
	if err := st.DropScheduled(ctx, five.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordingByID(ctx, five.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("taken back: %v", err)
	}
	if got, want := st.episodes(t, rowing), []string{"at 2026-12-10T20:00:00Z", "s1e1", "s1e2"}; !slices.Equal(got, want) {
		t.Errorf("episodes without it %q, not %q", got, want)
	}
	// Neither touches one under way.
	six := take("s1e6", at.Add(4*day))
	set(six, RecordingRecording, "six.ts", "")
	if err := errors.Join(st.MoveRecording(ctx, six.ID, at, "x"), st.DropScheduled(ctx, six.ID)); err != nil {
		t.Fatal(err)
	}
	if rec, err := st.RecordingByID(ctx, six.ID); err != nil || rec.Title != "Rowing" || !rec.Stop.Equal(six.Stop) {
		t.Errorf("under way %+v, %v", rec, err)
	}

	// Without its repeat, what is to come is called off, and the rest stays.
	take("s1e7", at.Add(5*day))
	if n, err := st.DeleteRecordingRepeat(ctx, rowing); err != nil || n != 1 {
		t.Errorf("deleted with %d, %v", n, err)
	}
	if _, err := st.DeleteRecordingRepeat(ctx, rowing); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
	left, err := st.Recordings(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range left {
		if rec.RepeatID != 0 || rec.State == RecordingScheduled && rec.Title == "Rowing" && rec.ID != asked.ID {
			t.Errorf("left %+v", rec)
		}
	}
	if got := st.episodes(t, rowing); len(got) != 0 {
		t.Errorf("episodes of none: %q", got)
	}
}
