// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Recordings made on the server (D89): the Recordings page turns recording
// on with the room it may take, and lists the recordings to come and the
// last ones made, which it can call off or delete.

// Recorder is what the admin needs of the recorder.
type Recorder interface {
	Dir() string
	Used() int64
	Cancel(id int64) bool
	// Changed says that a recording's file was deleted.
	Changed()
	// Wake starts the recordings that are due now without waiting.
	Wake()
	// RepeatFrom schedules what the guide shows of a recording that repeats,
	// from a time on (D194).
	RepeatFrom(ctx context.Context, repeat store.RecordingRepeat, from, now time.Time) error
}

// UseRecorder gives the admin the recorder; without it, the server does not
// record.
func (a *Admin) UseRecorder(r Recorder) { a.recorder = r }

// recordingCaps are the rooms, in gigabytes, that the Recordings page offers.
var recordingCaps = []int{0, 10, 25, 50, 100, 250, 500}

// recordingHours are the most hours, for a recording that runs until it is
// stopped, that the Recordings page offers (D98).
var recordingHours = []int{1, 2, 3, 4, 6, 8, 12, 24}

func checkRecordUntil(until string) error {
	if until != store.RecordUntilProgramme && until != store.RecordUntilStopped {
		return badEdit(http.StatusBadRequest, "bad_recordings_until", "A recording runs until the end of its programme, or until it is stopped.")
	}
	return nil
}

// setRecordUntil sets what a recording that a box starts on a channel runs
// until while the guide shows a programme: its end, or until it is
// stopped (D98).
func (a *Admin) setRecordUntil(ctx context.Context, until string) error {
	if err := checkRecordUntil(until); err != nil {
		return err
	}
	if err := a.store.SetRecordUntil(ctx, until); err != nil {
		return err
	}
	a.log.Info("what recordings run until set in the admin", "until", until)
	return nil
}

func checkRecordingHours(hours int) error {
	if hours < 1 || hours > store.MaxRecordingHours {
		return badEdit(http.StatusBadRequest, "bad_recordings_max_hours", "A recording that runs until it is stopped may run from 1 to %d hours.", store.MaxRecordingHours)
	}
	return nil
}

// setRecordingHours sets the most hours that a recording which runs until
// it is stopped may run (D98).
func (a *Admin) setRecordingHours(ctx context.Context, hours int) error {
	if err := checkRecordingHours(hours); err != nil {
		return err
	}
	if err := a.store.SetRecordingHours(ctx, hours); err != nil {
		return err
	}
	a.log.Info("the longest recording set in the admin", "hours", hours)
	return nil
}

// recordingEndForm sets from the Recordings page what a recording that a box
// starts on a channel runs until, and how long one that runs until it is
// stopped may run.
func (a *Admin) recordingEndForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	hours, err := strconv.Atoi(r.PostFormValue("hours"))
	if err != nil {
		hours = 0
	}
	err = a.setRecordUntil(ctx, r.PostFormValue("until"))
	if err == nil {
		err = a.setRecordingHours(ctx, hours)
	}
	done := fmt.Sprintf("A recording that a box starts on a channel stops at the end of its programme, or, without one in the guide, after at most %s.", hoursText(hours))
	if r.PostFormValue("until") == store.RecordUntilStopped {
		done = fmt.Sprintf("A recording that a box starts on a channel runs until it is stopped, or for at most %s.", hoursText(hours))
	}
	a.recordingsDone(w, r, s, err, done)
}

// recordingSourceName is the name of the folder source that recordings
// play from.
const recordingSourceName = "recordings"

func (a *Admin) checkRecordingsCap(gb int) error {
	if gb < 0 || gb > store.MaxRecordingsCap {
		return badEdit(http.StatusBadRequest, "bad_recordings_cap", "The room for recordings is a whole number of gigabytes, from 0 to %d.", store.MaxRecordingsCap)
	}
	if gb > 0 && a.recorder == nil {
		return badEdit(http.StatusServiceUnavailable, "no_recorder", "This server cannot record.")
	}
	return nil
}

// setRecordingsCap turns recording on with the room it may take, in
// gigabytes, or off with 0. Turning it on makes the recordings folder and,
// unless a source reads it already, a folder source for it, from which
// boxes play recordings on Movies.
func (a *Admin) setRecordingsCap(ctx context.Context, gb int) error {
	if err := a.checkRecordingsCap(gb); err != nil {
		return err
	}
	if gb > 0 {
		if err := a.recordingSource(ctx); err != nil {
			return err
		}
	}
	if err := a.store.SetRecordingsCap(ctx, gb); err != nil {
		return err
	}
	a.log.Info("recording set in the admin", "room_gb", gb)
	return nil
}

// recordingSource makes the recordings folder, and a folder source that
// reads it unless one does. When recordings_dir has changed, the source
// named recordings reads the new folder instead of the one before.
func (a *Admin) recordingSource(ctx context.Context) error {
	dir := a.recorder.Dir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return badEdit(http.StatusInternalServerError, "no_folder", "The recordings folder cannot be made: %v", err)
	}
	sources, err := a.store.Sources(ctx)
	if err != nil {
		return err
	}
	name := recordingSourceName
	names := map[string]bool{}
	var moved *store.Source
	var before source.Settings
	for i, s := range sources {
		names[s.Name] = true
		if s.Type != source.TypeFolder {
			continue
		}
		settings, err := a.store.SourceSettings(ctx, s.ID)
		if err != nil {
			continue
		}
		if filepath.Clean(settings.URL) == filepath.Clean(dir) {
			return nil
		}
		if s.Name == recordingSourceName {
			moved, before = &sources[i], settings
		}
	}
	if moved != nil {
		from := before.URL
		before.URL = dir
		if err := a.updateSource(ctx, moved.ID, before); err != nil {
			return err
		}
		a.log.Warn("the recordings folder changed, so its source reads the new one; recordings made before stay where they were",
			"source", moved.Name, "from", from, "to", dir)
		return nil
	}
	for i := 2; names[name]; i++ {
		name = recordingSourceName + "-" + strconv.Itoa(i)
	}
	_, err = a.addSource(ctx, source.Settings{Name: name, Type: source.TypeFolder, URL: dir}, false)
	return err
}

// PrepareRecordings makes the recordings folder and its source as the
// server starts, while recording is on, so that a recordings_dir changed
// in the configuration file takes effect at once.
func (a *Admin) PrepareRecordings(ctx context.Context) {
	if a.recorder == nil {
		return
	}
	gb, err := a.store.RecordingsCap(ctx)
	if err != nil || gb == 0 {
		if err != nil && ctx.Err() == nil {
			a.log.Error("cannot read the recordings' room", "error", err)
		}
		return
	}
	if err := a.recordingSource(ctx); err != nil && ctx.Err() == nil {
		a.log.Error("cannot make the recordings folder or its source", "error", err)
	}
}

// recordingsForm sets from the Recordings page the room that recordings may
// take, or turns recording off.
func (a *Admin) recordingsForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	gb, err := strconv.Atoi(r.PostFormValue("cap"))
	if err != nil {
		gb = -1
	}
	done := "Recording is off. The recordings made stay in their folder."
	if gb > 0 {
		done = fmt.Sprintf("Boxes can record, in up to %d GB.", gb)
	}
	a.recordingsDone(w, r, s, a.setRecordingsCap(r.Context(), gb), done)
}

func checkRecordingsFull(full string) error {
	if full != store.RecordingsFullStop && full != store.RecordingsFullWatched && full != store.RecordingsFullOldest {
		return badEdit(http.StatusBadRequest, "bad_recordings_full", "When recordings take all their room, Overscan stops, or deletes the oldest that somebody has watched, or the oldest.")
	}
	return nil
}

// setRecordingsFull sets what happens when recordings take all their room
// (D199).
func (a *Admin) setRecordingsFull(ctx context.Context, full string) error {
	if err := checkRecordingsFull(full); err != nil {
		return err
	}
	if err := a.store.SetRecordingsFull(ctx, full); err != nil {
		return err
	}
	a.log.Info("what happens when recordings take all their room set in the admin", "recordings_full", full)
	return nil
}

// recordingsFullForm sets it from the Recordings page.
func (a *Admin) recordingsFullForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	full := r.PostFormValue("full")
	done := map[string]string{
		store.RecordingsFullStop:    "Nothing goes by itself. When the room is used, recording stops, and Home says so.",
		store.RecordingsFullWatched: "When the room is used, the oldest recording that somebody has watched to the end goes, then the next.",
		store.RecordingsFullOldest:  "When the room is used, the oldest recording goes, then the next: those that somebody has watched first.",
	}[full]
	a.recordingsDone(w, r, s, a.setRecordingsFull(r.Context(), full), done)
}

// keepRecording sets whether a recording is kept when others go to make
// room.
func (a *Admin) keepRecording(ctx context.Context, id string, keep bool) (store.Recording, error) {
	rec, err := a.recording(ctx, id)
	if err != nil {
		return rec, err
	}
	if err := a.store.KeepRecording(ctx, rec.ID, keep); err != nil {
		return rec, err
	}
	rec.Keep = keep
	a.log.Info("a recording to keep set in the admin", "title", rec.Title, "channel", rec.Channel, "keep", keep)
	return rec, nil
}

// recordingAction calls off a recording, or deletes one with its file,
// from the Recordings page.
func (a *Admin) recordingAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	switch r.PathValue("action") {
	case "cancel":
		rec, err := a.cancelRecording(ctx, r.PathValue("id"))
		done := "Called off " + rec.Title + "."
		if rec.State == store.RecordingRecording {
			done = "Stopped " + rec.Title + ". What it recorded is kept."
		}
		if fromHome(r) {
			a.homeDone(w, r, s, err, done)
			return
		}
		a.recordingsDone(w, r, s, err, done)
	case "keep", "free":
		keep := r.PathValue("action") == "keep"
		rec, err := a.keepRecording(ctx, r.PathValue("id"), keep)
		done := rec.Title + " can go to make room."
		if keep {
			done = rec.Title + " stays until you delete it."
		}
		a.recordingsDone(w, r, s, err, done)
	case "delete":
		rec, err := a.deleteRecording(ctx, r.PathValue("id"))
		a.recordingsDone(w, r, s, err, "Deleted "+rec.Title+".")
	default:
		http.NotFound(w, r)
	}
}

var errNoRecording = badEdit(http.StatusNotFound, "not_found", "There is no such recording.")

// recording returns the recording whose ID is id.
func (a *Admin) recording(ctx context.Context, id string) (store.Recording, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return store.Recording{}, errNoRecording
	}
	rec, err := a.store.RecordingByID(ctx, n)
	if errors.Is(err, store.ErrNotFound) {
		return store.Recording{}, errNoRecording
	}
	return rec, err
}

// cancelRecording calls off a recording to come, or ends one under way,
// which keeps what it has written.
func (a *Admin) cancelRecording(ctx context.Context, id string) (store.Recording, error) {
	rec, err := a.recording(ctx, id)
	if err != nil {
		return rec, err
	}
	switch rec.State {
	case store.RecordingScheduled:
		err = a.store.SetRecordingState(ctx, rec.ID, store.RecordingCancelled, "", "", 0, "")
		if err == nil {
			a.log.Info("a recording called off in the admin", "title", rec.Title, "channel", rec.Channel)
		}
	case store.RecordingRecording:
		if a.recorder != nil {
			a.recorder.Cancel(rec.ID)
		}
		a.log.Info("a recording stopped in the admin, which keeps what it recorded", "title", rec.Title, "channel", rec.Channel)
	default:
		return rec, badEdit(http.StatusConflict, "not_to_come", "It is no longer to come.")
	}
	return rec, err
}

// deleteRecording deletes a recording that is no longer to come, with its
// file.
func (a *Admin) deleteRecording(ctx context.Context, id string) (store.Recording, error) {
	rec, err := a.recording(ctx, id)
	if err != nil {
		return rec, err
	}
	if rec.State == store.RecordingScheduled || rec.State == store.RecordingRecording {
		return rec, badEdit(http.StatusConflict, "to_come", "It is still to come or under way: call it off first.")
	}
	if rec.File != "" && a.recorder != nil {
		// Only a name, in the folder it was made in, else in the recordings
		// folder, where it may have been moved since.
		for _, dir := range recordingDirs(rec, a.recorder.Dir()) {
			err := os.Remove(filepath.Join(dir, filepath.Base(rec.File)))
			if err == nil {
				break
			}
			if !errors.Is(err, os.ErrNotExist) {
				return rec, badEdit(http.StatusInternalServerError, "no_delete", "Its file cannot be deleted: %v", err)
			}
		}
		a.recorder.Changed()
	}
	if err := a.store.DeleteRecording(ctx, rec.ID); err != nil {
		return rec, err
	}
	a.log.Info("a recording deleted in the admin", "title", rec.Title, "channel", rec.Channel)
	return rec, nil
}

// recordingDirs returns where rec's file may be: the folder it was made in,
// then the recordings folder now, dir.
func recordingDirs(rec store.Recording, dir string) []string {
	if rec.Dir == "" || filepath.Clean(rec.Dir) == filepath.Clean(dir) {
		return []string{dir}
	}
	return []string{filepath.Clean(rec.Dir), dir}
}

// apiRecording is a recording, as the API describes it.
type apiRecording struct {
	ID       int64     `json:"id"`
	Account  int64     `json:"account_id"`
	DeviceID int64     `json:"device_id"`
	EntryID  int64     `json:"entry_id"`
	Channel  string    `json:"channel"`
	Title    string    `json:"title"`
	Start    time.Time `json:"start"`
	Stop     time.Time `json:"stop"`
	// UntilStopped says that it runs until it is stopped, at the latest
	// until Stop (D98).
	UntilStopped bool `json:"until_stopped,omitempty"`
	// Timed says that a box set it by time, to run exactly from Start to
	// Stop (D101).
	Timed bool   `json:"timed,omitempty"`
	State string `json:"state"`
	File  string `json:"file,omitempty"`
	Bytes int64  `json:"bytes"`
	Error string `json:"error,omitempty"`
	// Repeat is the recording that repeats which it is one of (D194).
	Repeat int64 `json:"repeat_id,omitempty"`
	// Keep says that it does not go to make room for others, and Watched
	// that somebody watched it to the end (D199).
	Keep    bool `json:"keep"`
	Watched bool `json:"watched"`
}

// apiGone is a recording that was deleted to make room.
type apiGone struct {
	Channel   string    `json:"channel"`
	Title     string    `json:"title"`
	Start     time.Time `json:"start"`
	Watched   bool      `json:"watched"`
	DeletedAt time.Time `json:"deleted_at"`
}

func apiRecordingOf(r store.Recording) apiRecording {
	return apiRecording{ID: r.ID, Account: r.AccountID, DeviceID: r.DeviceID, EntryID: r.EntryID, Channel: r.Channel, Title: r.Title,
		Start: r.Start.UTC(), Stop: r.Stop.UTC(), UntilStopped: r.UntilStopped, Timed: r.Timed, State: r.State, File: r.File,
		Bytes: r.Size, Error: r.Error, Repeat: r.RepeatID, Keep: r.Keep}
}

// apiRecordings lists the recordings to come and under way, and the last
// made, with the room they take.
func (a *Admin) apiRecordings(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	ctx := r.Context()
	upcoming, err := a.store.Recordings(ctx, 0, store.RecordingScheduled, store.RecordingRecording)
	if a.editAnswer(w, err) {
		return
	}
	recent, err := a.store.RecentRecordings(ctx, 100)
	if a.editAnswer(w, err) {
		return
	}
	repeats, err := a.store.RecordingRepeats(ctx, 0)
	if a.editAnswer(w, err) {
		return
	}
	seen, err := a.watchedRecordings(ctx)
	if a.editAnswer(w, err) {
		return
	}
	gone, err := a.store.GoneRecordings(ctx, a.now(), 100)
	if a.editAnswer(w, err) {
		return
	}
	room, err := a.store.RecordingsCap(ctx)
	if a.editAnswer(w, err) {
		return
	}
	out := struct {
		CapGB     int            `json:"cap_gb"`
		UsedBytes int64          `json:"used_bytes"`
		Upcoming  []apiRecording `json:"upcoming"`
		Recent    []apiRecording `json:"recent"`
		Repeats   []apiRepeat    `json:"repeats"`
		Deleted   []apiGone      `json:"deleted"`
	}{CapGB: room, Upcoming: []apiRecording{}, Recent: []apiRecording{}, Repeats: []apiRepeat{}, Deleted: []apiGone{}}
	if a.recorder != nil {
		out.UsedBytes = a.recorder.Used()
	}
	for _, rec := range upcoming {
		out.Upcoming = append(out.Upcoming, apiRecordingOf(rec))
	}
	for _, rec := range recent {
		row := apiRecordingOf(rec)
		row.Watched = seen[rec.ID]
		out.Recent = append(out.Recent, row)
	}
	for _, g := range gone {
		out.Deleted = append(out.Deleted, apiGone{Channel: g.Channel, Title: g.Title, Start: g.Start.UTC(), Watched: g.Watched, DeletedAt: g.At.UTC()})
	}
	for _, repeat := range repeats {
		out.Repeats = append(out.Repeats, apiRepeatOf(repeat))
	}
	writeJSON(w, http.StatusOK, out)
}

// apiSchedule asks to record a programme of a channel of a lineup, the
// household's unless the request names another, by its start, as a box does
// from its guide.
func (a *Admin) apiSchedule(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body struct {
		EntryID int64     `json:"entry_id"`
		Start   time.Time `json:"start"`
		Account int64     `json:"account_id"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	rec, err := a.schedule(r.Context(), body.Account, body.EntryID, body.Start)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, apiRecordingOf(rec))
}

// errNoRecorder says that nobody could record a channel, or that the account
// chosen could not.
var errNoRecorder = badEdit(http.StatusConflict, "no_account", "Nobody who has this playlist also has this channel's source, so nobody can record it.")

// recordersOf returns the accounts that can have a channel recorded: those
// that have its lineup and use a source that it plays from (D114), the
// household first. While no account has the lineup, it is the household.
func (a *Admin) recordersOf(ctx context.Context, entry store.PlayableEntry) ([]store.Account, error) {
	accounts, err := a.store.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	has := func(acct store.Account) bool { return acct.LineupID == entry.LineupID }
	if !slices.ContainsFunc(accounts, has) {
		has = func(acct store.Account) bool { return acct.ID == householdAccount }
	}
	var out []store.Account
	for _, acct := range accounts {
		if !has(acct) || acct.Ended(a.now()) {
			continue
		}
		if _, err := acct.Sources.For(entry); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, acct)
	}
	slices.SortStableFunc(out, func(x, y store.Account) int {
		switch {
		case x.ID == householdAccount:
			return -1
		case y.ID == householdAccount:
			return 1
		}
		return 0
	})
	return out, nil
}

// toRecord looks up a programme of a lineup entry, for an account to have it
// recorded, or, if account is 0, for the first that can: it returns the
// entry, the programme and the account.
func (a *Admin) toRecord(ctx context.Context, account, entryID int64, start time.Time) (store.PlayableEntry, store.Programme, int64, error) {
	var entry store.PlayableEntry
	var p store.Programme
	gb, err := a.store.RecordingsCap(ctx)
	if err != nil {
		return entry, p, 0, err
	}
	if gb == 0 || a.recorder == nil {
		return entry, p, 0, badEdit(http.StatusConflict, "recording_off", "Recording is off: give recordings room first.")
	}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return entry, p, 0, err
	}
	noSuch := badEdit(http.StatusNotFound, "not_found", "The playlist has no such channel, or its guide no programme that starts then.")
	entry, err = a.store.PlayableEntry(ctx, entryID)
	if errors.Is(err, store.ErrNotFound) || err == nil && entry.LineupID != lineup {
		return entry, p, 0, noSuch
	}
	if err != nil {
		return entry, p, 0, err
	}
	p, err = a.store.ProgrammeAt(ctx, lineup, entryID, start)
	if errors.Is(err, store.ErrNotFound) {
		return entry, p, 0, noSuch
	}
	if err != nil {
		return entry, p, 0, err
	}
	people, err := a.recordersOf(ctx, entry)
	if err != nil {
		return entry, p, 0, err
	}
	if account == 0 && len(people) > 0 {
		account = people[0].ID
	}
	if !slices.ContainsFunc(people, func(acct store.Account) bool { return acct.ID == account }) {
		return entry, p, 0, errNoRecorder
	}
	return entry, p, account, nil
}

// schedule records a programme of a lineup entry that has not ended, for an
// account, or, if account is 0, for the first that can have it.
func (a *Admin) schedule(ctx context.Context, account, entryID int64, start time.Time) (store.Recording, error) {
	entry, p, account, err := a.toRecord(ctx, account, entryID, start)
	if err != nil {
		return store.Recording{}, err
	}
	now := a.now()
	if !p.Stop.After(now) {
		return store.Recording{}, badEdit(http.StatusConflict, "programme_ended", "The programme has ended.")
	}
	rec, err := a.store.ScheduleProgramme(ctx, store.Recording{AccountID: account, EntryID: entryID,
		Channel: entry.Name, Title: p.Title, Start: p.Start, Stop: p.Stop, CreatedAt: now}, now)
	if errors.Is(err, store.ErrRecorded) {
		return rec, badEdit(http.StatusConflict, "recorded", "The programme has been recorded already.")
	}
	if err != nil {
		return rec, err
	}
	if !rec.Start.After(now) {
		a.recorder.Wake()
	}
	a.log.Info("a recording scheduled in the admin", "title", rec.Title, "channel", rec.Channel,
		"start", rec.Start.UTC().Format(time.DateTime))
	return rec, nil
}

func (a *Admin) apiCancelRecording(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	rec, err := a.cancelRecording(r.Context(), r.PathValue("id"))
	if a.editAnswer(w, err) {
		return
	}
	if rec, err = a.store.RecordingByID(r.Context(), rec.ID); a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, apiRecordingOf(rec))
}

// apiKeepRecording sets whether a recording is kept when others go to make
// room.
func (a *Admin) apiKeepRecording(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body struct {
		Keep *bool `json:"keep"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Keep == nil {
		apiError(w, http.StatusBadRequest, "bad_json", "Give keep: true or false.")
		return
	}
	rec, err := a.keepRecording(r.Context(), r.PathValue("id"), *body.Keep)
	if a.editAnswer(w, err) {
		return
	}
	seen, err := a.watchedRecordings(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	row := apiRecordingOf(rec)
	row.Watched = seen[rec.ID]
	writeJSON(w, http.StatusOK, row)
}

func (a *Admin) apiDeleteRecording(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if _, err := a.deleteRecording(r.Context(), r.PathValue("id")); a.editAnswer(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sizeText says a size in megabytes or gigabytes.
func sizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n > 0:
		return fmt.Sprintf("%d MB", (n+(1<<20)-1)>>20)
	}
	return "0 MB"
}
