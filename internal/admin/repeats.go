// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Recordings that repeat (D194): a programme every week, or a whole series,
// asked for in the TV guide and listed on the Recordings page.

// repeatWhen says when a repeat records.
func repeatWhen(r store.RecordingRepeat) string {
	if r.Kind == store.RepeatSeries {
		return "The whole series"
	}
	return fmt.Sprintf("Every %s at about %02d:%02d", r.Weekday, r.Minute/60, r.Minute%60)
}

// repeatShort says the same in a word or two, beside a recording.
func repeatShort(kind string) string {
	if kind == store.RepeatSeries {
		return "whole series"
	}
	return "every week"
}

// repeatOf returns the repeat of a kind that a programme of a channel
// begins, without who it is for.
func repeatOf(kind string, entryID int64, channel string, p store.Programme, now time.Time) store.RecordingRepeat {
	at := p.Start.Local()
	return store.RecordingRepeat{EntryID: entryID, Channel: channel, Title: p.Title, Kind: kind, Weekday: at.Weekday(),
		Minute: at.Hour()*60 + at.Minute(), CreatedAt: now}
}

// repeat records a programme of a lineup entry again and again, every week
// or as a whole series, for an account, or, if account is 0, for the first
// that can have it. The programme may have ended: those to come are
// recorded.
func (a *Admin) repeat(ctx context.Context, account, entryID int64, start time.Time, kind string) (store.RecordingRepeat, error) {
	var none store.RecordingRepeat
	if kind != store.RepeatWeekly && kind != store.RepeatSeries {
		return none, badEdit(http.StatusBadRequest, "bad_repeat", "A programme is recorded every week (weekly), or as a whole series (series).")
	}
	entry, p, account, err := a.toRecord(ctx, account, entryID, start)
	if err != nil {
		return none, err
	}
	there, err := a.store.RecordingRepeats(ctx, entryID)
	if err != nil {
		return none, err
	}
	for _, r := range there {
		if r.Takes(p, time.Local) && (r.Kind == kind || r.Kind == store.RepeatSeries) {
			return none, badEdit(http.StatusConflict, "repeats", "It is recorded already: %s.", repeatShort(r.Kind))
		}
	}
	now := a.now()
	r := repeatOf(kind, entryID, entry.Name, p, now)
	r.AccountID = account
	if r.ID, err = a.store.AddRecordingRepeat(ctx, r); err != nil {
		return none, err
	}
	from := now
	if p.Start.Before(now) && p.Stop.After(now) {
		from = p.Start
	}
	if err := a.recorder.RepeatFrom(ctx, r, from, now); err != nil {
		return r, err
	}
	a.log.Info("a recording that repeats set in the admin", "title", r.Title, "channel", r.Channel, "repeats", r.Kind)
	return r, nil
}

var errNoRepeat = badEdit(http.StatusNotFound, "not_found", "There is no such recording that repeats.")

// stopRepeat stops a recording that repeats, and calls off what it has to
// come. It returns the repeat, and how many were called off.
func (a *Admin) stopRepeat(ctx context.Context, id string) (store.RecordingRepeat, int, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return store.RecordingRepeat{}, 0, errNoRepeat
	}
	r, err := a.store.RecordingRepeatByID(ctx, n)
	if errors.Is(err, store.ErrNotFound) {
		return r, 0, errNoRepeat
	}
	if err != nil {
		return r, 0, err
	}
	off, err := a.store.DeleteRecordingRepeat(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return r, 0, errNoRepeat
	}
	if err == nil {
		a.log.Info("a recording that repeats stopped in the admin", "title", r.Title, "channel", r.Channel, "called_off", off)
	}
	return r, off, err
}

// stoppedText says what stopping a repeat did.
func stoppedText(r store.RecordingRepeat, off int) string {
	text := r.Title + " is no longer recorded every week."
	if r.Kind == store.RepeatSeries {
		text = "The series " + r.Title + " is no longer recorded."
	}
	switch {
	case off == 1:
		text += " The one to come is called off."
	case off > 1:
		text += fmt.Sprintf(" The %d to come are called off.", off)
	}
	return text
}

// repeatRow is a recording that repeats as the Recordings page lists it.
type repeatRow struct {
	store.RecordingRepeat
	For  string
	Next time.Time // when the next one to come begins, zero while there is none
	More int       // how many come after that one
	Gone bool      // its channel is in the playlist no more
	now  time.Time
}

// When says when it records.
func (r repeatRow) When() string { return repeatWhen(r.RecordingRepeat) }

// NextText says when the next one is.
func (r repeatRow) NextText() string {
	if r.Next.IsZero() {
		return ""
	}
	return dayText(r.Next, r.now) + " at " + clockText(r.Next)
}

// repeatRows lists the recordings that repeat, given what is to come and
// the accounts' names.
func (a *Admin) repeatRows(ctx context.Context, names map[int64]string, now time.Time) ([]repeatRow, error) {
	repeats, err := a.store.RecordingRepeats(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := make([]repeatRow, 0, len(repeats))
	for _, r := range repeats {
		row := repeatRow{RecordingRepeat: r, For: names[r.AccountID], now: now}
		toCome, err := a.store.RepeatToCome(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		if len(toCome) > 0 {
			row.Next, row.More = toCome[0].Start, len(toCome)-1
		}
		if _, err := a.store.PlayableEntry(ctx, r.EntryID); errors.Is(err, store.ErrNotFound) {
			row.Gone = true
		} else if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// stopRepeatForm stops a recording that repeats from the Recordings page.
func (a *Admin) stopRepeatForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	repeat, off, err := a.stopRepeat(r.Context(), r.PathValue("id"))
	a.recordingsDone(w, r, s, err, stoppedText(repeat, off))
}

// apiRepeat is a recording that repeats, as the API describes it.
type apiRepeat struct {
	ID        int64     `json:"id"`
	Account   int64     `json:"account_id"`
	EntryID   int64     `json:"entry_id"`
	Channel   string    `json:"channel"`
	Title     string    `json:"title"`
	Kind      string    `json:"repeat"`
	Weekday   string    `json:"weekday,omitempty"`
	Time      string    `json:"time,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func apiRepeatOf(r store.RecordingRepeat) apiRepeat {
	out := apiRepeat{ID: r.ID, Account: r.AccountID, EntryID: r.EntryID, Channel: r.Channel, Title: r.Title, Kind: r.Kind, CreatedAt: r.CreatedAt.UTC()}
	if r.Kind == store.RepeatWeekly {
		out.Weekday, out.Time = strings.ToLower(r.Weekday.String()), fmt.Sprintf("%02d:%02d", r.Minute/60, r.Minute%60)
	}
	return out
}

// apiAddRepeat asks to record a programme again and again.
func (a *Admin) apiAddRepeat(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body struct {
		EntryID int64     `json:"entry_id"`
		Start   time.Time `json:"start"`
		Account int64     `json:"account_id"`
		Repeat  string    `json:"repeat"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	repeat, err := a.repeat(r.Context(), body.Account, body.EntryID, body.Start, body.Repeat)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, apiRepeatOf(repeat))
}

func (a *Admin) apiDeleteRepeat(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if _, _, err := a.stopRepeat(r.Context(), r.PathValue("id")); a.editAnswer(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
