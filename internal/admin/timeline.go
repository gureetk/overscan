// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"time"

	"overscan.gureet.ca/internal/store"
)

// A timeline: programmes side by side along the hours, as Home shows what is
// on (D189). The pages allow no styles of their own, so it is a grid of
// slots of five minutes, and classes of admin.css place each thing on it:
// at-6 is half an hour from its left edge, and for-12 an hour long.

// slotLength is how long a slot of a timeline is.
const slotLength = 5 * time.Minute

// timeline is the part of the day that a page shows.
type timeline struct {
	Start time.Time
	Slots int // of slotLength
	Now   time.Time
}

// newTimeline returns the timeline of a number of half hours that starts at
// the half hour before from.
func newTimeline(from, now time.Time, halfHours int) timeline {
	from = from.Local().Truncate(time.Minute)
	start := from.Add(-time.Duration(from.Minute()%30) * time.Minute)
	return timeline{Start: start, Slots: halfHours * 6, Now: now}
}

// End is when it ends.
func (t timeline) End() time.Time { return t.Start.Add(time.Duration(t.Slots) * slotLength) }

// slot is the slot that a time falls closest to, within the timeline.
func (t timeline) slot(at time.Time) int {
	n := int((at.Sub(t.Start) + slotLength/2) / slotLength)
	return max(0, min(t.Slots, n))
}

// NowAt is the slot of now.
func (t timeline) NowAt() int { return min(t.slot(t.Now), t.Slots-1) }

// mark is a time that a timeline names above it.
type mark struct {
	At   int
	Text string
}

// Marks names the half hours, but for those that the clock's own label would
// cover.
func (t timeline) Marks() []mark {
	var out []mark
	for i := 0; i < t.Slots; i += 6 {
		at := t.Start.Add(time.Duration(i) * slotLength)
		if d := t.Now.Sub(at); d < 20*time.Minute && d > -12*time.Minute {
			continue
		}
		out = append(out, mark{At: i, Text: clockText(at)})
	}
	return out
}

// show is something that a timeline shows: a programme, a film or a
// recording.
type show struct {
	At, For int // slots from the left, and how many it takes
	Title   string
	When    string // such as "until 21:00"
	On      bool   // it is on now, or under way
	Before  bool   // it began before the timeline does
	After   bool   // it goes on after the timeline ends
	Open    bool   // nobody knows when it ends
}

// Label says it all, for the pointer that rests on one too short for its
// words.
func (s show) Label() string {
	if s.When == "" {
		return s.Title
	}
	return s.Title + ", " + s.When
}

// place puts something on the timeline; ok is false for what falls outside
// it, or is too short to show.
func (t timeline) place(start, stop time.Time, title string) (s show, ok bool) {
	from, to := t.slot(start), t.slot(stop)
	if to <= from {
		return show{}, false
	}
	s = show{At: from, For: to - from, Title: title, When: clockText(start),
		On:     !start.After(t.Now) && stop.After(t.Now),
		Before: start.Before(t.Start), After: stop.After(t.End())}
	if s.On || s.Before {
		s.When = "until " + clockText(stop)
	}
	return s, true
}

// after puts a programme after the one before it, which ends at the slot
// end, since a guide can have two that overlap, and then says where this
// one ends; ok is false if nothing of it is left to show.
func (s *show) after(end *int) (ok bool) {
	if over := *end - s.At; over > 0 {
		s.At += over
		s.For -= over
	}
	if s.For <= 0 {
		return false
	}
	*end = s.At + s.For
	return true
}

// programmes puts a channel's programmes on the timeline.
func (t timeline) programmes(ps []store.Programme) []show {
	var out []show
	end := 0
	for _, p := range ps {
		if s, ok := t.place(p.Start, p.Stop, p.Title); ok && s.after(&end) {
			out = append(out, s)
		}
	}
	return out
}
