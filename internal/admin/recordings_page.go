// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/store"
)

// The Recordings tab (D187): the recordings to come and those made, with
// the room that they may take beside them (D89).

// shownRecordings is how many recordings to come, and how many made, the
// page lists.
const shownRecordings = 100

// hdBytesPerHour is about what an hour of an HD channel takes, to say how
// many hours the room left holds: 8 Mbit/s.
const hdBytesPerHour = 8_000_000 / 8 * 3600

// recordingRow is a recording as the page lists it.
type recordingRow struct {
	store.Recording
	For    string // the device that asked for it, or the account
	Repeat string // "every week" or "whole series" for one of a recording that repeats
	Seen   bool   // somebody watched it to the end
	now    time.Time
}

// Now reports whether it is being recorded.
func (r recordingRow) Now() bool { return r.State == store.RecordingRecording }

// Day names the day it starts on.
func (r recordingRow) Day() string { return dayText(r.Start, r.now) }

// From says when it starts.
func (r recordingRow) From() string { return clockText(r.Start) }

// Hours says from when to when it runs.
func (r recordingRow) Hours() string {
	if r.UntilStopped {
		return "From " + clockText(r.Start) + ", until stopped"
	}
	hours := clockText(r.Start) + " to " + clockText(r.Stop)
	if r.Timed {
		hours += ", set by time"
	}
	return hours
}

// Soon says how long until it starts if that is within half a day, or that
// it runs.
func (r recordingRow) Soon() string {
	switch {
	case r.Now() && r.UntilStopped:
		return "Recording now, until " + clockText(r.Stop) + " at the latest"
	case r.Now():
		return "Recording now"
	case !r.Start.After(r.now):
		return "Starts now"
	case r.Start.Sub(r.now) > 12*time.Hour:
		return ""
	}
	return "Starts " + soonText(r.Start, r.now)
}

// Length says how long it runs, or ran.
func (r recordingRow) Length() string { return lengthText(r.Stop.Sub(r.Start)) }

// Trouble says what went wrong with one that was made, or "".
func (r recordingRow) Trouble() string {
	switch {
	case r.State == store.RecordingCancelled:
		return "Called off"
	case r.State != store.RecordingFailed:
		return ""
	case r.File == "":
		return "Nothing recorded: " + r.Error
	}
	return "Cut short: " + r.Error
}

// Fate says what holds for one that was made: that somebody watched it, and
// that it is kept, or "".
func (r recordingRow) Fate() string {
	switch {
	case r.File == "":
		return ""
	case r.Seen && r.Keep:
		return "Watched, and kept"
	case r.Seen:
		return "Watched"
	case r.Keep:
		return "Kept"
	}
	return ""
}

// goneRow is a recording that was deleted to make room, as the page names
// it.
type goneRow struct {
	store.GoneRecording
	now time.Time
}

// Text says what it was, and when and why it went.
func (g goneRow) Text() string {
	text := dayText(g.Start, g.now) + " from " + g.Channel
	if g.Watched {
		text += ", watched"
	} else {
		text += ", not watched to the end"
	}
	return text + ". Deleted " + whenText(g.At, g.now) + "."
}

// shownGone is how many of the recordings deleted to make room the page
// names.
const shownGone = 20

// recordingsData is what the Recordings page shows.
type recordingsData struct {
	CanRecord bool   // this server records programmes
	Cap       int    // the room recordings may take, in gigabytes; 0 while recording is off
	Used      int64  // the room they take, in bytes
	Dir       string // the folder they are written in
	Until     string // what a recording that a box starts on a channel runs until (D98)
	Hours     int    // the most hours that one which runs until stopped may run
	Upcoming  []recordingRow
	Repeats   []repeatRow
	Recent    []recordingRow
	Full      string    // what happens when they take all their room (D199)
	Stuck     bool      // they take it, and nothing goes to make some
	Gone      []goneRow // those that went to make room
}

// Goes reports whether old recordings go when there is no room.
func (d recordingsData) Goes() bool { return d.Full != store.RecordingsFullStop }

// UsedPercent is how much of the room is used, to 100.
func (d recordingsData) UsedPercent() int {
	if d.Cap <= 0 {
		return 0
	}
	return int(min(100, d.Used*100/(int64(d.Cap)<<30)))
}

// HoursLeft says about how many hours of an HD channel the room left
// holds, or "" while there is none.
func (d recordingsData) HoursLeft() string {
	n := int((int64(d.Cap)<<30 - d.Used) / hdBytesPerHour)
	if n < 1 {
		return ""
	}
	return hoursText(n)
}

// Caps returns the rooms for recordings that the page offers, with the one
// set if it is another.
func (d recordingsData) Caps() []int { return withChoice(recordingCaps, d.Cap) }

// HourChoices returns the most hours that the page offers for a recording
// which runs until it is stopped, with the one set if it is another.
func (d recordingsData) HourChoices() []int { return withChoice(recordingHours, d.Hours) }

// withChoice returns choices, in order, with n among them.
func withChoice(choices []int, n int) []int {
	if slices.Contains(choices, n) {
		return choices
	}
	choices = append(slices.Clone(choices), n)
	slices.Sort(choices)
	return choices
}

func (a *Admin) recordingsData(ctx context.Context) (recordingsData, error) {
	var d recordingsData
	var err error
	if d.Cap, err = a.store.RecordingsCap(ctx); err != nil {
		return d, err
	}
	if d.Until, err = a.store.RecordUntil(ctx); err != nil {
		return d, err
	}
	if d.Hours, err = a.store.RecordingHours(ctx); err != nil {
		return d, err
	}
	if d.Full, err = a.store.RecordingsFull(ctx); err != nil {
		return d, err
	}
	now := a.now()
	if a.recorder != nil {
		d.CanRecord, d.Dir, d.Used = true, a.recorder.Dir(), a.recorder.Used()
		if d.Stuck, err = a.recordingsStuck(ctx, d.Cap, d.Used, now); err != nil {
			return d, err
		}
	}
	gone, err := a.store.GoneRecordings(ctx, now, shownGone)
	if err != nil {
		return d, err
	}
	for _, g := range gone {
		d.Gone = append(d.Gone, goneRow{g, now})
	}
	seen, err := a.watchedRecordings(ctx)
	if err != nil {
		return d, err
	}
	upcoming, err := a.store.Recordings(ctx, shownRecordings, store.RecordingScheduled, store.RecordingRecording)
	if err != nil {
		return d, err
	}
	recent, err := a.store.RecentRecordings(ctx, shownRecordings)
	if err != nil {
		return d, err
	}
	devices, err := a.deviceNames(ctx)
	if err != nil {
		return d, err
	}
	accounts, err := a.store.Accounts(ctx)
	if err != nil {
		return d, err
	}
	names := make(map[int64]string, len(accounts))
	for _, acct := range accounts {
		names[acct.ID] = acct.Name
	}
	if d.Repeats, err = a.repeatRows(ctx, names, now); err != nil {
		return d, err
	}
	kinds := make(map[int64]string, len(d.Repeats))
	for _, r := range d.Repeats {
		kinds[r.ID] = repeatShort(r.Kind)
	}
	rows := func(recs []store.Recording) []recordingRow {
		out := make([]recordingRow, len(recs))
		for i, rec := range recs {
			out[i] = recordingRow{Recording: rec, For: devices[rec.DeviceID], Repeat: kinds[rec.RepeatID], Seen: seen[rec.ID], now: now}
			if out[i].For == "" {
				out[i].For = names[rec.AccountID]
			}
		}
		return out
	}
	d.Upcoming, d.Recent = rows(upcoming), rows(recent)
	return d, nil
}

// watchedRecordings returns the IDs of the recordings that somebody has
// watched to the end.
func (a *Admin) watchedRecordings(ctx context.Context) (map[int64]bool, error) {
	if a.recorder == nil {
		return nil, nil
	}
	return a.store.WatchedRecordings(ctx, a.recorder.Dir())
}

// recordingsStuck reports whether the recordings take all of their room, gb
// gigabytes, and no old one may go to make some.
func (a *Admin) recordingsStuck(ctx context.Context, gb int, used int64, now time.Time) (bool, error) {
	if gb == 0 || used < int64(gb)<<30 {
		return false, nil
	}
	full, err := a.store.RecordingsFull(ctx)
	if err != nil {
		return false, err
	}
	spare, err := a.store.SpareRecordings(ctx, a.recorder.Dir(), full, now)
	return len(spare) == 0, err
}

// recordingsPage shows the Recordings page.
func (a *Admin) recordingsPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showRecordings(w, r, s, http.StatusOK, view{})
}

func (a *Admin) showRecordings(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view) {
	d, err := a.recordingsData(r.Context())
	if err != nil {
		a.log.Error("cannot list the recordings", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "Recordings", "recordings", &s, d
	a.render(w, r, status, "recordings", v)
}

// recordingsDone answers a change made on the Recordings page: the page
// again with what happened, or for a plain form, a move back to it.
func (a *Admin) recordingsDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error, notice string) {
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showRecordings(w, r, s, bad.status, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change the recordings", "error", err)
		a.showRecordings(w, r, s, http.StatusInternalServerError, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showRecordings(w, r, s, http.StatusOK, view{Notice: notice})
	default:
		http.Redirect(w, r, "/admin/recordings", http.StatusSeeOther)
	}
}

// hoursText says a number of hours: "1 hour", "4 hours".
func hoursText(n int) string {
	if n == 1 {
		return "1 hour"
	}
	return strconv.Itoa(n) + " hours"
}
