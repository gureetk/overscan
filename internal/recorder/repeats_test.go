// SPDX-License-Identifier: AGPL-3.0-or-later

package recorder

import (
	"context"
	"slices"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// setGuide gives the recorder's channel a guide.
func setGuide(t *testing.T, st *store.Store, at time.Time, ps ...store.GuideProgramme) {
	t.Helper()
	ctx := context.Background()
	sources, err := st.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	channels, err := st.GuideChannels(ctx, sources[0].ID)
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels %+v, %v", channels, err)
	}
	w, err := st.BeginGuide(ctx, sources[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		p.ChannelID = channels[0].ID
		if err := w.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(ctx, at, "a test's guide"); err != nil {
		t.Fatal(err)
	}
}

// TestRepeat schedules a series and a weekly programme from the guide, and
// follows them as the guide changes (D194).
func TestRepeat(t *testing.T) {
	was := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = was })
	r, st, entry := newRecorder(t, &fakeHub{})
	ctx := context.Background()
	// A Monday.
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	p := func(day, hour, minutes int, title, subtitle string) store.GuideProgramme {
		start := time.Date(2026, 12, 14+day, hour, 0, 0, 0, time.UTC)
		return store.GuideProgramme{Start: start, Stop: start.Add(time.Duration(minutes) * time.Minute), Title: title, SubTitle: subtitle}
	}
	add := func(kind, title string) store.RecordingRepeat {
		t.Helper()
		repeat := store.RecordingRepeat{AccountID: 1, EntryID: entry, Channel: "Example News", Title: title, Kind: kind,
			Weekday: time.Wednesday, Minute: 21 * 60, CreatedAt: now}
		id, err := st.AddRecordingRepeat(ctx, repeat)
		if err != nil {
			t.Fatal(err)
		}
		repeat.ID = id
		return repeat
	}
	look := func(what string, want ...string) {
		t.Helper()
		if err := r.Repeat(ctx); err != nil {
			t.Fatal(err)
		}
		recs, err := st.Recordings(ctx, 0, store.RecordingScheduled)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, rec := range recs {
			got = append(got, rec.Start.UTC().Format("Mon 2 15:04")+" to "+rec.Stop.UTC().Format("15:04")+" "+rec.Title)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, not %q", what, got, want)
		}
	}
	setGuide(t, st, now, p(0, 11, 120, "Rowing", "S1 E1"), p(1, 20, 60, "Rowing", "S1 E2"), p(1, 23, 60, "Rowing", "S1 E2"),
		p(2, 20, 60, "Sailing", ""), p(2, 21, 60, "Late", ""), p(3, 20, 60, "Rowing", "S1 E3"), p(9, 21, 60, "Late", ""))
	look("with nothing to repeat")
	add(store.RepeatWeekly, "Late")
	look("weekly", "Wed 16 21:00 to 22:00 Late", "Wed 23 21:00 to 22:00 Late")
	rowing := add(store.RepeatSeries, "Rowing")
	// The one that is on now is recorded if it is asked for.
	if err := r.RepeatFrom(ctx, rowing, now.Add(-time.Hour), now); err != nil {
		t.Fatal(err)
	}
	all := []string{"Mon 14 11:00 to 13:00 Rowing", "Tue 15 20:00 to 21:00 Rowing", "Wed 16 21:00 to 22:00 Late", "Thu 17 20:00 to 21:00 Rowing",
		"Wed 23 21:00 to 22:00 Late"}
	look("with a series", all...)
	look("once more", all...)

	// One called off stays off, and one deleted by hand too.
	recs, err := st.RepeatScheduled(ctx, rowing.ID)
	if err != nil || len(recs) != 3 {
		t.Fatalf("of the series %+v, %v", recs, err)
	}
	if err := st.SetRecordingState(ctx, recs[0].ID, store.RecordingCancelled, "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	look("with one called off", all[1:]...)

	// The guide moves: one ends later, one is on another day, and one is
	// gone, with nothing in its place.
	now = now.Add(24 * time.Hour)
	setGuide(t, st, now, p(1, 20, 75, "Rowing", "S1 E2"), p(2, 21, 60, "Sailing", ""), p(3, 20, 60, "Sailing", ""), p(4, 22, 60, "Rowing", "S1 E3"))
	look("after the guide moved", "Tue 15 20:00 to 21:15 Rowing", "Fri 18 22:00 to 23:00 Rowing", "Wed 23 21:00 to 22:00 Late")

	// One that failed is recorded when it is on again.
	if recs, err = st.RepeatScheduled(ctx, rowing.ID); err != nil || len(recs) != 2 {
		t.Fatalf("of the series %+v, %v", recs, err)
	}
	if err := st.SetRecordingState(ctx, recs[0].ID, store.RecordingFailed, "", "", 0, errNothing); err != nil {
		t.Fatal(err)
	}
	now = now.Add(12 * time.Hour)
	setGuide(t, st, now, p(2, 9, 60, "Rowing", "S1 E2"), p(4, 22, 60, "Rowing", "S1 E3"))
	look("after one failed", "Wed 16 09:00 to 10:00 Rowing", "Fri 18 22:00 to 23:00 Rowing", "Wed 23 21:00 to 22:00 Late")

	// Nothing is scheduled past the end of its account, nor while recording
	// is off.
	if err := st.SetRecordingsCap(ctx, 0); err != nil {
		t.Fatal(err)
	}
	setGuide(t, st, now, p(2, 9, 60, "Rowing", "S1 E2"), p(4, 22, 60, "Rowing", "S1 E3"), p(5, 22, 60, "Rowing", "S1 E4"), p(7, 22, 60, "Rowing", "S1 E5"))
	off := []string{"Wed 16 09:00 to 10:00 Rowing", "Fri 18 22:00 to 23:00 Rowing", "Wed 23 21:00 to 22:00 Late"}
	look("while recording is off", off...)
	if err := st.SetRecordingsCap(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAccountExpiry(ctx, 1, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	look("of an account that ends", off[0], off[1], "Sat 19 22:00 to 23:00 Rowing", off[2])
}

// TestRepeatAllDay schedules no more than so many of a channel that shows
// one series all day.
func TestRepeatAllDay(t *testing.T) {
	r, st, entry := newRecorder(t, &fakeHub{})
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	var ps []store.GuideProgramme
	for i := range 2 * mostRepeats {
		start := now.Add(time.Duration(i+1) * 30 * time.Minute)
		ps = append(ps, store.GuideProgramme{Start: start, Stop: start.Add(30 * time.Minute), Title: "Rowing"})
	}
	setGuide(t, st, now, ps...)
	if _, err := st.AddRecordingRepeat(ctx, store.RecordingRepeat{AccountID: 1, EntryID: entry, Channel: "Example News", Title: "Rowing",
		Kind: store.RepeatSeries, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.Repeat(ctx); err != nil {
			t.Fatal(err)
		}
		if recs, err := st.Recordings(ctx, 0, store.RecordingScheduled); err != nil || len(recs) != mostRepeats {
			t.Fatalf("%d are scheduled, %v", len(recs), err)
		}
	}
}
