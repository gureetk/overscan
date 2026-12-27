// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"overscan.gureet.ca/internal/source"
)

func TestSpareRecordings(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	now := time.Date(2026, 11, 13, 20, 0, 0, 0, time.UTC)
	src := addSources(t, s, source.Settings{Name: "recordings", Type: source.TypeFolder, URL: "/recordings"},
		source.Settings{Name: "films", Type: source.TypeFolder, URL: "/srv/films"})

	// The recordings, by their titles, from the oldest on.
	ids := map[string]int64{}
	add := func(title, state, file string) {
		t.Helper()
		start := now.Add(time.Duration(len(ids)-100) * time.Hour)
		rec, err := s.ScheduleRecording(ctx, Recording{AccountID: 1, EntryID: 7, Channel: "Alpha", Title: title, Start: start,
			Stop: start.Add(time.Hour), CreatedAt: start})
		if err != nil {
			t.Fatal(err)
		}
		ids[title] = rec.ID
		if err := s.SetRecordingState(ctx, rec.ID, state, "/recordings", file, 10, ""); err != nil {
			t.Fatal(err)
		}
	}
	add("Kept", RecordingDone, "Kept.ts")
	add("New", RecordingDone, "New.ts")
	add("Seen", RecordingDone, "Seen.ts")
	add("Cut short", RecordingFailed, "Cut.ts")
	add("Failed", RecordingFailed, "")
	add("Seen episode", RecordingDone, "Boats S01E02.ts")
	add("Half seen", RecordingDone, "Half.ts")
	add("Being watched", RecordingDone, "Watching.ts")
	add("Seen elsewhere", RecordingDone, "Elsewhere.ts")
	add("In another folder", RecordingDone, "Moved.ts")
	if err := s.SetRecordingState(ctx, ids["In another folder"], RecordingDone, "/srv/before", "Moved.ts", 10, ""); err != nil {
		t.Fatal(err)
	}
	add("Now", RecordingRecording, "Now.ts")
	add("Later", RecordingScheduled, "")
	if err := s.KeepRecording(ctx, ids["Kept"], true); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepRecording(ctx, 9999, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("keep none: %v", err)
	}

	var films, others []LibraryTitle
	for _, file := range []string{"Kept.ts", "Seen.ts", "Half.ts", "Watching.ts"} {
		films = append(films, LibraryTitle{Key: file, Name: file})
	}
	others = append(others, LibraryTitle{Key: "Elsewhere.ts", Name: "Elsewhere"})
	for _, l := range []struct {
		source int64
		kind   string
		titles []LibraryTitle
	}{
		{src["recordings"], KindMovie, films},
		{src["films"], KindMovie, others},
		{src["recordings"], KindSeries, []LibraryTitle{{Key: "show:boats", Name: "Boats"}}},
	} {
		if _, err := s.ApplyLibrary(ctx, l.source, l.kind, nil, l.titles, now); err != nil {
			t.Fatal(err)
		}
	}
	idOf := func(table, key string) int64 {
		t.Helper()
		var id int64
		if err := s.db.QueryRow("SELECT id FROM "+table+" WHERE source_key = ?", key).Scan(&id); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return id
	}
	film := func(file string) int64 { return idOf("titles", file) }
	watch := func(p Progress) {
		t.Helper()
		if err := s.SetProgress(ctx, 1, p); err != nil {
			t.Fatal(err)
		}
	}
	long := now.Add(-20 * time.Hour)
	watch(Progress{TitleID: film("Kept.ts"), Finished: true, WatchedAt: long})
	watch(Progress{TitleID: film("Seen.ts"), Finished: true, WatchedAt: long})
	watch(Progress{TitleID: film("Half.ts"), Position: 60, WatchedAt: long})
	watch(Progress{TitleID: film("Watching.ts"), Position: 60, WatchedAt: now.Add(-time.Minute)})
	watch(Progress{TitleID: film("Elsewhere.ts"), Finished: true, WatchedAt: long})
	show := film("show:boats")
	if err := s.SetSeriesDetails(ctx, show, TitleDetails{}, []LibraryEpisode{{Key: "Boats S01E02.ts", Season: 1, Number: 2}}, now); err != nil {
		t.Fatal(err)
	}
	episode := idOf("episodes", "Boats S01E02.ts")
	watch(Progress{TitleID: show, EpisodeID: episode, Finished: true, WatchedAt: long})

	for full, want := range map[string][]string{
		RecordingsFullStop:    nil,
		RecordingsFullWatched: {"Seen", "Seen episode"},
		RecordingsFullOldest:  {"Seen", "Seen episode", "New", "Cut short", "Half seen", "Seen elsewhere"},
	} {
		spare, err := s.SpareRecordings(ctx, "/recordings", full, now)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i, r := range spare {
			got = append(got, r.Title)
			if r.Watched != (i < 2) {
				t.Errorf("%s: %s counts as watched: %v", full, r.Title, r.Watched)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v go, want %v", full, got, want)
		}
	}
	seen, err := s.WatchedRecordings(ctx, "/recordings")
	if err != nil || len(seen) != 3 || !seen[ids["Kept"]] || !seen[ids["Seen"]] || !seen[ids["Seen episode"]] {
		t.Errorf("watched: %v, %v", seen, err)
	}

	// Those that went are named for a month.
	spare, _ := s.SpareRecordings(ctx, "/recordings", RecordingsFullOldest, now)
	if err := s.RecordingGone(ctx, spare[0], now.Add(-31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i, r := range spare[1:3] {
		if err := s.RecordingGone(ctx, r, now.Add(time.Duration(i-5)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	gone, err := s.GoneRecordings(ctx, now, 10)
	if err != nil || len(gone) != 2 || gone[0].Title != "New" || gone[0].Watched || gone[1].Title != "Seen episode" || !gone[1].Watched ||
		!gone[0].At.Equal(now.Add(-4*time.Hour)) || !gone[0].Start.Equal(spare[2].Start) {
		t.Errorf("gone: %+v, %v", gone, err)
	}
	if _, err := s.RecordingByID(ctx, ids["New"]); !errors.Is(err, ErrNotFound) {
		t.Errorf("one that went is still there: %v", err)
	}
	if err := s.RecordingGone(ctx, spare[0], now); !errors.Is(err, ErrNotFound) {
		t.Errorf("one that went goes again: %v", err)
	}
}

func TestRecordingsFull(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	for _, v := range []string{RecordingsFullWatched, RecordingsFullOldest, RecordingsFullStop} {
		if err := s.SetRecordingsFull(ctx, v); err != nil {
			t.Fatal(err)
		}
		if got, err := s.RecordingsFull(ctx); err != nil || got != v {
			t.Errorf("set %q: %q, %v", v, got, err)
		}
	}
	if err := s.SetRecordingsFull(ctx, "newest"); err == nil {
		t.Error("a choice that is none was taken")
	}
}
