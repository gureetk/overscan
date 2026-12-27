// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"testing"
	"time"
)

// inZone has the test run by the clock of the zone name.
func inZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	was := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = was })
	return loc
}

func TestDayText(t *testing.T) {
	loc := inZone(t, "America/Toronto")
	now := time.Date(2027, 5, 14, 20, 42, 0, 0, loc) // a Friday, past midnight in UTC
	for _, tc := range []struct {
		t    time.Time
		want string
	}{
		{time.Date(2027, 5, 14, 21, 0, 0, 0, loc), "Tonight"},
		{time.Date(2027, 5, 14, 9, 0, 0, 0, loc), "Today"},
		{time.Date(2027, 5, 14, 19, 0, 0, 0, loc), "Today"}, // already past
		{time.Date(2027, 5, 15, 0, 30, 0, 0, loc).UTC(), "Tomorrow"},
		{time.Date(2027, 5, 13, 23, 30, 0, 0, loc).UTC(), "Yesterday"},
		{time.Date(2027, 5, 18, 20, 0, 0, 0, loc), "Tuesday"},
		{time.Date(2027, 5, 9, 20, 0, 0, 0, loc), "Sunday"},
		{time.Date(2027, 5, 21, 20, 0, 0, 0, loc), "Fri 21 May"},
		{time.Date(2026, 12, 31, 20, 0, 0, 0, loc), "Thu 31 Dec 2026"},
	} {
		if got := dayText(tc.t, now); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.t, got, tc.want)
		}
	}
	// The day that the clocks change is a day as any other.
	if got := dayText(time.Date(2027, 3, 14, 12, 0, 0, 0, loc), time.Date(2027, 3, 13, 23, 0, 0, 0, loc)); got != "Tomorrow" {
		t.Errorf("over the clocks' change: %q", got)
	}
}

func TestTimesAsWords(t *testing.T) {
	loc := inZone(t, "Europe/London")
	now := time.Date(2027, 7, 1, 12, 0, 0, 0, time.UTC)
	if got := clockText(now); got != "13:00" {
		t.Errorf("clockText: %q", got)
	}
	for d, want := range map[time.Duration]string{35 * time.Minute: "35 min", time.Hour: "1 h", 145 * time.Minute: "2 h 25 min"} {
		if got := lengthText(d); got != want {
			t.Errorf("lengthText(%v): %q, want %q", d, got, want)
		}
	}
	for d, want := range map[time.Duration]string{20 * time.Second: "now", time.Minute: "in 1 minute", 18 * time.Minute: "in 18 minutes",
		3 * time.Hour: "in 3 hours", 50 * time.Hour: "in 2 days"} {
		if got := soonText(now.Add(d), now); got != want {
			t.Errorf("soonText(%v): %q, want %q", d, got, want)
		}
	}
	if got := zoneText(now); got != "Europe/London (UTC+1)" {
		t.Errorf("zoneText in summer: %q", got)
	}
	if got := zoneText(time.Date(2027, 1, 1, 0, 0, 0, 0, loc)); got != "Europe/London (UTC)" {
		t.Errorf("zoneText in winter: %q", got)
	}
	inZone(t, "Asia/Kolkata")
	if got := zoneText(now); got != "Asia/Kolkata (UTC+5:30)" {
		t.Errorf("zoneText: %q", got)
	}
}
