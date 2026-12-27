// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
)

func TestRecordings(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	if n, err := st.RecordingsCap(ctx); err != nil || n != 0 {
		t.Fatalf("room at first %d, %v", n, err)
	}
	if err := st.SetRecordingsCap(ctx, MaxRecordingsCap+1); err == nil {
		t.Error("a room past the most")
	}
	if err := st.SetRecordingsCap(ctx, 25); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.RecordingsCap(ctx); n != 25 {
		t.Errorf("room %d", n)
	}

	src, err := st.AddSource(ctx, source.Settings{Name: "main", URL: "http://provider.example/main.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyCatalog(ctx, src, []CatalogChannel{{IdentityKey: "1", Name: "Example News",
		StreamURL: "http://streams.example/1.ts"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cs, err := st.LineupChannels(ctx, DefaultLineupID)
	if err != nil || len(cs) != 1 {
		t.Fatalf("channels %+v, %v", cs, err)
	}
	at := time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC)
	schedule := func(title string, start time.Time) Recording {
		t.Helper()
		r, err := st.ScheduleRecording(ctx, Recording{AccountID: 1, DeviceID: 2, EntryID: cs[0].EntryID, Channel: "Example News",
			Title: title, Start: start, Stop: start.Add(time.Hour), CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := schedule("News", at)
	if first.State != RecordingScheduled || first.Title != "News" || !first.Start.Equal(at) {
		t.Fatalf("scheduled %+v", first)
	}
	// Asking again keeps the one scheduled, as it is.
	if again := schedule("News again", at); again.ID != first.ID || again.Title != "News" {
		t.Errorf("again %+v", again)
	}
	// One called off is scheduled again; one made stays made.
	if err := st.SetRecordingState(ctx, first.ID, RecordingCancelled, "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if again := schedule("News", at); again.ID != first.ID || again.State != RecordingScheduled {
		t.Errorf("called off, then again %+v", again)
	}
	if err := st.SetRecordingState(ctx, first.ID, RecordingDone, "/srv/recordings", "News.ts", 188, ""); err != nil {
		t.Fatal(err)
	}
	if again := schedule("News", at); again.State != RecordingDone || again.File != "News.ts" || again.Size != 188 ||
		again.Dir != "/srv/recordings" {
		t.Errorf("made, then again %+v", again)
	}

	// One that failed after it had begun to write keeps its file.
	part := schedule("Part", at.Add(-4*time.Hour))
	if err := st.SetRecordingState(ctx, part.ID, RecordingFailed, "/srv/recordings", "Part.ts", 376, "the recordings folder is full"); err != nil {
		t.Fatal(err)
	}
	if again := schedule("Part", at.Add(-4*time.Hour)); again.ID != part.ID || again.State != RecordingFailed || again.File != "Part.ts" ||
		again.Size != 376 || !again.Kept() {
		t.Errorf("failed part-way, then again %+v", again)
	}
	if err := st.DeleteRecording(ctx, part.ID); err != nil {
		t.Fatal(err)
	}

	later := schedule("Later", at.Add(2*time.Hour))
	failed := schedule("Failed", at.Add(-2*time.Hour))
	if err := st.SetRecordingState(ctx, failed.ID, RecordingFailed, "", "", 0, "its source would not play the channel"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.Recordings(ctx, 0, RecordingScheduled, RecordingRecording); len(list) != 1 || list[0].ID != later.ID {
		t.Errorf("to come %+v", list)
	}
	if list, _ := st.RecentRecordings(ctx, 10); len(list) != 2 || list[0].ID != first.ID || list[1].ID != failed.ID {
		t.Errorf("recent %+v", list)
	}
	counts, err := st.RecordingCounts(ctx)
	if err != nil || counts[RecordingScheduled] != 1 || counts[RecordingDone] != 1 || counts[RecordingFailed] != 1 {
		t.Errorf("counts %v, %v", counts, err)
	}

	// Pruning forgets the failed one with no file, once it is old enough.
	if n, err := st.PruneRecordings(ctx, at.Add(-2*time.Hour)); err != nil || n != 0 {
		t.Errorf("pruned %d, %v", n, err)
	}
	if n, err := st.PruneRecordings(ctx, at); err != nil || n != 1 {
		t.Errorf("pruned %d, %v", n, err)
	}
	if _, err := st.RecordingByID(ctx, failed.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("pruned: %v", err)
	}
	if err := st.DeleteRecording(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteRecording(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
}

// How long a recording that a box starts on a channel runs, and the one a
// channel has under way or due now (D98).
func TestRecordNow(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	if v, err := st.RecordUntil(ctx); err != nil || v != RecordUntilProgramme {
		t.Fatalf("until at first %q, %v", v, err)
	}
	if h, err := st.RecordingHours(ctx); err != nil || h != DefaultRecordingHours {
		t.Fatalf("hours at first %d, %v", h, err)
	}
	if err := st.SetRecordUntil(ctx, "forever"); err == nil {
		t.Error("an unknown end")
	}
	for _, bad := range []int{0, MaxRecordingHours + 1} {
		if err := st.SetRecordingHours(ctx, bad); err == nil {
			t.Errorf("%d hours", bad)
		}
	}
	if err := st.SetRecordUntil(ctx, RecordUntilStopped); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRecordingHours(ctx, 6); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.RecordUntil(ctx); v != RecordUntilStopped {
		t.Errorf("until %q", v)
	}
	if h, _ := st.RecordingHours(ctx); h != 6 {
		t.Errorf("hours %d", h)
	}

	now := time.Unix(1_800_000_000, 0)
	if _, err := st.ActiveRecording(ctx, 7, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("none: %v", err)
	}
	later, err := st.ScheduleRecording(ctx, Recording{EntryID: 7, Channel: "one", Title: "Later", Start: now.Add(time.Hour),
		Stop: now.Add(2 * time.Hour), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	open, err := st.ScheduleRecording(ctx, Recording{EntryID: 7, Channel: "one", Title: "one", Start: now,
		Stop: now.Add(4 * time.Hour), UntilStopped: true, CreatedAt: now})
	if err != nil || !open.UntilStopped {
		t.Fatalf("until stopped %+v, %v", open, err)
	}
	if got, err := st.ActiveRecording(ctx, 7, now); err != nil || got.ID != open.ID {
		t.Errorf("due now %+v, %v", got, err)
	}
	if got, err := st.ActiveRecording(ctx, 7, now.Add(90*time.Minute)); err != nil || got.ID != later.ID {
		t.Errorf("an hour and a half later %+v, %v", got, err)
	}
	if err := st.SetRecordingState(ctx, open.ID, RecordingDone, "", "one.ts", 188, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ActiveRecording(ctx, 7, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("after it was made: %v", err)
	}
}

// TestEndedRecordings checks the list of an account's recordings of the
// last day that are done or failed, the latest first (D100).
func TestEndedRecordings(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	add := func(account int64, title string, ago time.Duration, state string) {
		t.Helper()
		r, err := st.ScheduleRecording(ctx, Recording{AccountID: account, EntryID: 7, Channel: "one", Title: title,
			Start: now.Add(-ago), Stop: now.Add(-ago + time.Hour), CreatedAt: now.Add(-ago)})
		if err != nil {
			t.Fatal(err)
		}
		if state != RecordingScheduled {
			if err := st.SetRecordingState(ctx, r.ID, state, "", title+".ts", 188, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(1, "Done", 3*time.Hour, RecordingDone)
	add(1, "Failed", 2*time.Hour, RecordingFailed)
	add(1, "Called off", time.Hour, RecordingCancelled)
	add(1, "Old", 30*time.Hour, RecordingDone)
	add(1, "Under way", 10*time.Minute, RecordingRecording)
	add(2, "Another account's", 20*time.Minute, RecordingDone)
	got, err := st.EndedRecordings(ctx, 1, now.Add(-24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, r := range got {
		titles = append(titles, r.Title)
	}
	if strings.Join(titles, ",") != "Failed,Done" {
		t.Errorf("ended %v", titles)
	}
	if got, _ := st.EndedRecordings(ctx, 1, now.Add(-24*time.Hour), 1); len(got) != 1 || got[0].Title != "Failed" {
		t.Errorf("at most one: %+v", got)
	}
}

// TestRecordingsByTime checks that a recording set by time keeps that it
// was, runs exactly as set, and that the recordings of a lineup entry that
// overlap a time are found (D101).
func TestRecordingsByTime(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	timed, err := st.ScheduleRecording(ctx, Recording{EntryID: 7, Channel: "one", Title: "one", Start: now.Add(time.Hour),
		Stop: now.Add(2 * time.Hour), Timed: true, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if !timed.Timed || !timed.Exact() || timed.UntilStopped {
		t.Errorf("timed %+v", timed)
	}
	programme, err := st.ScheduleRecording(ctx, Recording{EntryID: 7, Channel: "one", Title: "Later", Start: now.Add(3 * time.Hour),
		Stop: now.Add(4 * time.Hour), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if programme.Timed || programme.Exact() {
		t.Errorf("a programme's %+v", programme)
	}
	for _, c := range []struct {
		from, to time.Duration
		want     int64
	}{
		{0, time.Hour, 0},
		{30 * time.Minute, 90 * time.Minute, timed.ID},
		{90 * time.Minute, 200 * time.Minute, timed.ID},
		{2 * time.Hour, 3 * time.Hour, 0},
		{150 * time.Minute, 5 * time.Hour, programme.ID},
	} {
		got, err := st.OverlappingRecording(ctx, 7, now.Add(c.from), now.Add(c.to))
		if c.want == 0 && !errors.Is(err, ErrNotFound) || c.want != 0 && (err != nil || got.ID != c.want) {
			t.Errorf("%v to %v: %+v, %v", c.from, c.to, got, err)
		}
	}
	// Another entry's, and one called off, do not count.
	if _, err := st.OverlappingRecording(ctx, 8, now, now.Add(5*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("another entry: %v", err)
	}
	if err := st.SetRecordingState(ctx, timed.ID, RecordingCancelled, "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.OverlappingRecording(ctx, 7, now.Add(time.Hour), now.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("called off: %v", err)
	}
}

// The rest of a programme whose recording ended and kept its file is a
// recording of its own, and the first stays as it is.
func TestScheduleProgramme(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC)
	schedule := func(account int64, start, now time.Time) (Recording, error) {
		return st.ScheduleProgramme(ctx, Recording{AccountID: account, EntryID: 7, Channel: "Example News", Title: "News",
			Start: start, Stop: start.Add(time.Hour), CreatedAt: now}, now)
	}
	end := func(id int64, state, file, why string) {
		t.Helper()
		if err := st.SetRecordingState(ctx, id, state, "", file, int64(len(file)), why); err != nil {
			t.Fatal(err)
		}
	}
	first, err := schedule(1, at, at.Add(-time.Hour))
	if err != nil || first.State != RecordingScheduled || !first.Start.Equal(at) {
		t.Fatalf("scheduled %+v, %v", first, err)
	}
	// Nothing came of it: it is scheduled again as it was.
	end(first.ID, RecordingFailed, "", "its source would not play the channel")
	if again, err := schedule(1, at, at.Add(time.Minute)); err != nil || again.ID != first.ID || again.State != RecordingScheduled || !again.Start.Equal(at) {
		t.Errorf("failed with no file, then again %+v, %v", again, err)
	}
	// It failed half an hour in, and either account asks for the rest.
	end(first.ID, RecordingFailed, "first.ts", "the recordings folder is full")
	half := at.Add(30 * time.Minute)
	rest, err := schedule(2, at, half)
	if err != nil || rest.ID == first.ID || rest.AccountID != 2 || rest.State != RecordingScheduled || !rest.Start.Equal(half) || !rest.Stop.Equal(first.Stop) {
		t.Errorf("the rest %+v, %v", rest, err)
	}
	// Asked for again while it is due or under way, it is the same one.
	for _, state := range []string{RecordingScheduled, RecordingRecording} {
		if state == RecordingRecording {
			end(rest.ID, state, "rest.ts", "")
		}
		if again, err := schedule(1, at, half.Add(time.Minute)); err != nil || again.ID != rest.ID || again.State != state {
			t.Errorf("the rest while %s: %+v, %v", state, again, err)
		}
	}
	// And that one can end early too, more than once, even in one second.
	end(rest.ID, RecordingDone, "rest.ts", "")
	last, err := schedule(1, at, half.Add(2*time.Minute))
	if err != nil || last.ID == rest.ID || last.ID == first.ID {
		t.Errorf("the last of it %+v, %v", last, err)
	}
	end(last.ID, RecordingFailed, "last.ts", "the recordings folder is full")
	if again, err := schedule(1, at, half.Add(2*time.Minute)); !errors.Is(err, ErrRecorded) {
		t.Errorf("in the same second %+v, %v", again, err)
	}
	for id, file := range map[int64]string{first.ID: "first.ts", rest.ID: "rest.ts", last.ID: "last.ts"} {
		if got, err := st.RecordingByID(ctx, id); err != nil || got.File != file || !got.Kept() {
			t.Errorf("kept %+v, %v", got, err)
		}
	}

	// A recording begins a minute before its programme. One that failed in
	// that minute leaves the whole programme to record; one that was stopped
	// then was made.
	next := at.Add(2 * time.Hour)
	early, _ := schedule(1, next, next.Add(-time.Hour))
	end(early.ID, RecordingFailed, "early.ts", "the recordings folder is full")
	if rest, err := schedule(1, next, next.Add(-20*time.Second)); err != nil || rest.ID == early.ID || !rest.Start.Equal(next.Add(-20*time.Second)) {
		t.Errorf("failed before the programme began, then again %+v, %v", rest, err)
	}
	if rest, err := st.RecordingByID(ctx, early.ID); err != nil || rest.File != "early.ts" {
		t.Errorf("kept %+v, %v", rest, err)
	}
	end(early.ID, RecordingDone, "early.ts", "")
	if again, err := schedule(1, next, next.Add(-10*time.Second)); !errors.Is(err, ErrRecorded) {
		t.Errorf("stopped before the programme began, then again %+v, %v", again, err)
	}
}

// A recording that is in the two minutes after its programme is not one of
// the programme that follows it.
func TestRecordingOfTheProgrammeBefore(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC)
	schedule := func(start, now time.Time) Recording {
		t.Helper()
		r, err := st.ScheduleProgramme(ctx, Recording{AccountID: 1, EntryID: 7, Channel: "Example News", Title: "News",
			Start: start, Stop: start.Add(time.Hour), CreatedAt: now}, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	before := schedule(at, at)
	if err := st.SetRecordingState(ctx, before.ID, RecordingRecording, "", "before.ts", 0, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ActiveRecording(ctx, 7, at.Add(59*time.Minute)); err != nil || got.ID != before.ID {
		t.Errorf("while its programme is on %+v, %v", got, err)
	}
	next := at.Add(time.Hour)
	if got, err := st.ActiveRecording(ctx, 7, next.Add(time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Errorf("once the next programme is on %+v, %v", got, err)
	}
	// The next one failed in the minute before it began.
	early := schedule(next, at)
	if err := st.SetRecordingState(ctx, early.ID, RecordingFailed, "", "early.ts", 188, "the recordings folder is full"); err != nil {
		t.Fatal(err)
	}
	if rest := schedule(next, next.Add(-30*time.Second)); rest.ID == before.ID || rest.ID == early.ID || rest.State != RecordingScheduled {
		t.Errorf("the next programme again %+v", rest)
	}
}

// RecordingsOf finds the recordings of some channels in a part of the day,
// whatever became of them, and GuideReach how far those channels' guide
// goes (D193).
func TestRecordingsOfSome(t *testing.T) {
	st := openTest(t, newPath(t))
	ctx := context.Background()
	src := addSources(t, st, source.Settings{Name: "main", URL: "http://provider.example/main.m3u"})["main"]
	at := time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC)
	if _, err := st.ApplyCatalog(ctx, src, []CatalogChannel{{IdentityKey: "1", Name: "One", StreamURL: "http://streams.example/1.ts"},
		{IdentityKey: "2", Name: "Two", StreamURL: "http://streams.example/2.ts"}}, at); err != nil {
		t.Fatal(err)
	}
	entries, _, err := st.LineupEntries(ctx, DefaultLineupID, EntryQuery{})
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries %+v, %v", entries, err)
	}
	one, two := entries[0].ID, entries[1].ID
	for i, r := range []Recording{{EntryID: one, Start: at, Title: "News"}, {EntryID: one, Start: at.Add(time.Hour), Title: "Weather"},
		{EntryID: two, Start: at, Title: "Bowls"}} {
		r.AccountID, r.Stop, r.CreatedAt = 1, r.Start.Add(time.Hour), at
		made, err := st.ScheduleRecording(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := st.SetRecordingState(ctx, made.ID, RecordingDone, "", "News.ts", 188, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		from, to time.Time
		entries  []int64
		want     string
	}{
		{at, at.Add(2 * time.Hour), []int64{one}, "News, Weather"},
		{at, at.Add(time.Hour), []int64{one, two}, "News, Bowls"},
		{at.Add(time.Hour), at.Add(3 * time.Hour), []int64{one, two}, "Weather"},
		{at, at.Add(time.Hour), nil, ""},
	} {
		recs, err := st.RecordingsOf(ctx, tc.from, tc.to, tc.entries...)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range recs {
			got = append(got, r.Title)
		}
		if strings.Join(got, ", ") != tc.want {
			t.Errorf("of %v from %v to %v: %q, want %q", tc.entries, tc.from, tc.to, got, tc.want)
		}
	}

	if reach, err := st.GuideReach(ctx, DefaultLineupID, one, two); err != nil || !reach.IsZero() {
		t.Errorf("without a guide it reaches %v, %v", reach, err)
	}
	channels, err := st.GuideChannels(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.BeginGuide(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	for _, gc := range channels {
		start := at
		if gc.Name == "Two" {
			start = at.Add(48 * time.Hour)
		}
		if err := w.Add(ctx, GuideProgramme{ChannelID: gc.ID, Start: start, Stop: start.Add(time.Hour), Title: gc.Name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(ctx, at, "hash"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		entries []int64
		want    time.Time
	}{{[]int64{one}, at}, {[]int64{one, two}, at.Add(48 * time.Hour)}, {nil, time.Time{}}} {
		if reach, err := st.GuideReach(ctx, DefaultLineupID, tc.entries...); err != nil || !reach.Equal(tc.want) {
			t.Errorf("the guide of %v reaches %v, want %v, %v", tc.entries, reach, tc.want, err)
		}
	}
}
