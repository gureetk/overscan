// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/backups"
	"overscan.gureet.ca/internal/store"
)

// The Backups page of the Settings tab and the backups in the API (D198):
// the database's backups are made, downloaded, taken from a file, deleted
// and put back there, and the page sets when the server makes them by
// itself. (A channel's backups, which play in its place, are in backups.go.)

const backupsPath = "/admin/settings/backups"

// backupKeeps are how many of its own backups the server can be set to keep
// on the page.
var backupKeeps = []int{3, 7, 14, 30}

// UseBackups gives the admin what keeps the backups; without it, there are
// none.
func (a *Admin) UseBackups(k *backups.Keeper) { a.copies = k }

// withBackups serves fn where the server keeps backups.
func (a *Admin) withBackups(fn signedInFn) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		if a.copies == nil {
			a.notFound(w, r)
			return
		}
		fn(w, r, s)
	}
}

// backupRow is a backup as the page lists it.
type backupRow struct {
	backups.Backup
	Now time.Time
}

// When says when the backup was made.
func (b backupRow) When() string {
	return dayText(b.At, b.Now) + ", " + clockText(b.At)
}

// Moment says when the backup was made, with its date whatever today is.
func (b backupRow) Moment() string { return b.At.Local().Format("Monday 2 January 2006, 15:04") }

// URL is the page of the backup.
func (b backupRow) URL() string { return backupsPath + "/" + b.Name }

// Why says what made the backup.
func (b backupRow) Why() string {
	return map[backups.Kind]string{
		backups.ByHand:        "By hand",
		backups.Scheduled:     "On schedule",
		backups.BeforeUpgrade: "Before a new version changed the database",
		backups.BeforeRestore: "Before another backup was put back",
		backups.Uploaded:      "From a file",
		backups.Other:         b.Name + ", a file in the folder",
	}[b.Kind]
}

// backupsData is what the Backups page shows, and the page of one backup.
type backupsData struct {
	Every    string // when the server makes them by itself
	Keep     int
	Keeps    []int
	Rows     []backupRow
	Dir      string
	Failed   string // why the last scheduled one failed
	Restored string // the one that is in place since the server started
	Refused  string // why the one that was to be put back was not

	// Of one backup.
	One     backupRow
	Facts   store.BackupFacts
	Holds   string
	Older   bool // an older version of Overscan made it
	Trouble string
}

// backupsPage shows the Backups page.
func (a *Admin) backupsPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showBackups(w, r, s, http.StatusOK, view{})
}

// showBackups renders the Backups page with v's alerts.
func (a *Admin) showBackups(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view) {
	d, err := a.backupsData(r.Context())
	if err != nil {
		a.log.Error("cannot read the backups", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Backups", "Something went wrong; the server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Page, v.Session, v.Data = "Backups, Settings", "settings", "backups", &s, d
	a.render(w, r, status, "backups", v)
}

func (a *Admin) backupsData(ctx context.Context) (backupsData, error) {
	d := backupsData{Keeps: backupKeeps, Dir: a.copies.Dir()}
	set, err := a.store.BackupSchedule(ctx)
	if err != nil {
		return d, err
	}
	d.Every, d.Keep = set.Every, set.Keep
	if !slices.Contains(d.Keeps, d.Keep) {
		d.Keeps = append(slices.Clone(d.Keeps), d.Keep)
		slices.Sort(d.Keeps)
	}
	all, err := a.copies.List()
	if err != nil {
		return d, err
	}
	now := a.now()
	for _, b := range all {
		d.Rows = append(d.Rows, backupRow{b, now})
	}
	if at, err := a.copies.Failed(); err != nil {
		d.Failed = whenText(at, now) + ": " + backupTrouble(err)
	}
	if res := a.copies.Restored(); res != nil {
		if res.Err != nil {
			d.Refused = "The backup could not be opened, so Overscan goes on with the database that it had. The server's log says why."
		} else {
			d.Restored = "The backup was put back " + sinceText(a.started, now) + "."
		}
	}
	return d, nil
}

// backupTrouble says in a sentence why a backup could not be made or put
// back.
func backupTrouble(err error) string {
	switch {
	case errors.Is(err, backups.ErrNoRoom):
		return "the disk has no room for it."
	case errors.Is(err, os.ErrPermission):
		return "Overscan may not write in the backups folder."
	}
	return "the server's log says why."
}

// dataBackupError turns what the keeper of the backups answers into mistakes
// that the request can put right.
func dataBackupError(err error) error {
	switch {
	case errors.Is(err, backups.ErrNotFound):
		return badEdit(http.StatusNotFound, "not_found", "There is no such backup.")
	case errors.Is(err, backups.ErrTooLarge):
		return badEdit(http.StatusRequestEntityTooLarge, "file_too_large", "The file is larger than %d GB, which no backup is.", backups.MaxUpload>>30)
	case errors.Is(err, backups.ErrNoRoom):
		return badEdit(http.StatusInsufficientStorage, "no_room", "The server's disk has no room for it. Delete some backups or recordings first.")
	case errors.Is(err, backups.ErrNoRestart):
		return badEdit(http.StatusConflict, "no_restart", "This server cannot start itself again. The backup guide says how to put a backup back by hand.")
	case errors.Is(err, store.ErrNewerBackup):
		return badEdit(http.StatusConflict, "newer_backup", "A newer version of Overscan made this backup. Install that version first, then put the backup back.")
	case errors.Is(err, store.ErrNotBackup):
		return badEdit(http.StatusBadRequest, "not_a_backup", "This file is not a backup of Overscan, or it is damaged.")
	}
	return err
}

// backupsDone answers a change made on the Backups page.
func (a *Admin) backupsDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error, notice string) {
	err = dataBackupError(err)
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showBackups(w, r, s, bad.status, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change the backups", "error", err)
		a.showBackups(w, r, s, http.StatusInternalServerError, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showBackups(w, r, s, http.StatusOK, view{Notice: notice})
	default:
		http.Redirect(w, r, backupsPath, http.StatusSeeOther)
	}
}

// makeBackupForm makes a backup from the page.
func (a *Admin) makeBackupForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	b, err := a.copies.Make(r.Context())
	a.backupsDone(w, r, s, err, "Backed up, "+sizeText(b.Size)+". Download it to keep it somewhere else too.")
}

// setBackupEvery sets when the server makes backups by itself.
func (a *Admin) setBackupEvery(ctx context.Context, every string) error {
	set, err := a.store.BackupSchedule(ctx)
	if err != nil {
		return err
	}
	set.Every = every
	return a.setBackupSchedule(ctx, set)
}

// setBackupKeep sets how many of the backups that it makes by itself the
// server keeps.
func (a *Admin) setBackupKeep(ctx context.Context, n int) error {
	set, err := a.store.BackupSchedule(ctx)
	if err != nil {
		return err
	}
	set.Keep = n
	return a.setBackupSchedule(ctx, set)
}

func (a *Admin) setBackupSchedule(ctx context.Context, set store.BackupSchedule) error {
	if err := checkBackupEvery(set.Every); err != nil {
		return err
	}
	if err := checkBackupKeep(set.Keep); err != nil {
		return err
	}
	if err := a.store.SetBackupSchedule(ctx, set); err != nil {
		return err
	}
	a.log.Info("the backups' schedule set in the admin", "every", set.Every, "keep", set.Keep)
	if a.copies != nil {
		a.copies.Wake()
	}
	return nil
}

func checkBackupEvery(every string) error {
	if every != store.BackupNever && every != store.BackupNightly && every != store.BackupWeekly {
		return badEdit(http.StatusBadRequest, "bad_backup_every", "Backups are made every night, every week or never.")
	}
	return nil
}

func checkBackupKeep(n int) error {
	if n < 1 || n > store.MaxBackupKeep {
		return badEdit(http.StatusBadRequest, "bad_backup_keep", "Keep from 1 to %d backups.", store.MaxBackupKeep)
	}
	return nil
}

// backupScheduleForm sets the schedule from the page, whose two lists are
// one form.
func (a *Admin) backupScheduleForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	was, err := a.store.BackupSchedule(r.Context())
	if err != nil {
		a.backupsDone(w, r, s, err, "")
		return
	}
	set := store.BackupSchedule{Every: r.PostFormValue("every"), Keep: was.Keep}
	if r.PostForm.Has("keep") {
		set.Keep, _ = strconv.Atoi(r.PostFormValue("keep"))
	}
	done := "Overscan makes no backups by itself."
	if set.Every != store.BackupNever {
		done = fmt.Sprintf("Overscan backs itself up %s, and keeps the last %d of those.",
			map[string]string{store.BackupNightly: "every night at 4:00", store.BackupWeekly: "every Monday at 4:00"}[set.Every], set.Keep)
		if was.Every == store.BackupNever {
			done += " It makes the first one now."
		}
	}
	a.backupsDone(w, r, s, a.setBackupSchedule(r.Context(), set), done)
}

// backupPage shows what a backup holds and what putting it back does.
func (a *Admin) backupPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	b, err := a.copies.Get(r.PathValue("file"))
	if err != nil {
		a.backupsDone(w, r, s, err, "")
		return
	}
	a.showBackup(w, r, s, http.StatusOK, b, view{})
}

func (a *Admin) showBackup(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, b backups.Backup, v view) {
	d := backupsData{One: backupRow{b, a.now()}}
	latest, err := a.store.SchemaVersion(r.Context())
	if err == nil {
		d.Facts, err = a.copies.Check(r.Context(), b)
	}
	var bad *editError
	switch err = dataBackupError(err); {
	case errors.As(err, &bad):
		d.Trouble = bad.text
	case err != nil:
		a.log.Error("cannot read a backup", "file", b.Name, "error", err)
		d.Trouble = "Overscan cannot read this file; the server's log says why."
	default:
		f := d.Facts
		d.Older = f.Schema < latest
		d.Holds = andList([]string{
			count(f.Sources) + " " + plural(f.Sources, "source"),
			count(f.Accounts) + " " + map[bool]string{true: "person", false: "people"}[f.Accounts == 1],
			count(f.Devices) + " " + map[bool]string{true: "box", false: "boxes"}[f.Devices == 1],
		})
	}
	v.Title, v.Section, v.Page, v.Session, v.Data = "Go back to a backup, Settings", "settings", "backups", &s, d
	a.render(w, r, status, "backup", v)
}

// downloadBackup sends a backup's file.
func (a *Admin) downloadBackup(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	b, err := a.copies.Get(r.PathValue("file"))
	if err != nil {
		a.backupsDone(w, r, s, err, "")
		return
	}
	if err := a.sendBackup(w, r, b); err != nil {
		a.log.Error("cannot send a backup", "file", b.Name, "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
	}
}

// sendBackup answers with a backup's file, unless it cannot be opened.
func (a *Admin) sendBackup(w http.ResponseWriter, r *http.Request, b backups.Backup) error {
	f, err := os.Open(a.copies.Path(b))
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": b.Name}))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", b.At, f)
	return nil
}

// backupAction puts a backup back, or deletes it, from its page.
func (a *Admin) backupAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	b, err := a.copies.Get(r.PathValue("file"))
	if err != nil {
		a.backupsDone(w, r, s, err, "")
		return
	}
	switch r.PathValue("action") {
	case "delete":
		a.backupsDone(w, r, s, a.copies.Delete(b.Name), "Deleted the backup.")
	case "restore":
		err := dataBackupError(a.copies.Restore(r.Context(), b))
		var bad *editError
		switch {
		case errors.As(err, &bad):
			a.showBackup(w, r, s, bad.status, b, view{Error: bad.text})
		case err != nil:
			a.log.Error("cannot put a backup back", "file", b.Name, "error", err)
			a.showBackup(w, r, s, http.StatusInternalServerError, b, view{Error: "Something went wrong; the server's log says what."})
		default:
			// The server stops once it has answered. The page asks for the
			// next one until the server answers again, and that sends it to
			// the sign-in, since the backup has no sessions.
			w.Header().Set("HX-Replace-Url", backupsPath)
			a.render(w, r, http.StatusOK, "backup-restarting", view{Title: "Overscan starts again", Section: "settings", Page: "backups", Session: &s,
				Data: backupsData{One: backupRow{b, a.now()}}})
		}
	default:
		a.notFound(w, r)
	}
}

// backupsRestarted answers the page that waits for the server to start
// again, while its session still lasts: there is nothing to see yet.
func (a *Admin) backupsRestarted(w http.ResponseWriter, _ *http.Request, _ store.AdminSession) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// uploadBackup takes a backup from a file, and shows what it holds. The file
// may be large, so it goes straight to the backups folder: the form's token
// comes before it, and is checked before any of the file is read.
func (a *Admin) uploadBackup() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.authenticate(r)
		if !ok {
			toSignIn(w, r)
			return
		}
		if a.copies == nil {
			a.notFound(w, r)
			return
		}
		b, err := a.readBackupForm(w, r, s)
		switch {
		case errors.Is(err, errNoCSRF):
			a.message(w, r, http.StatusForbidden, "This form has expired",
				"The page that sent it is out of date. Go back, reload it and try again.", &s)
		case errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, io.ErrUnexpectedEOF):
			a.message(w, r, http.StatusBadRequest, "This upload was cut short",
				"Its file stopped arriving, or came too slowly. Go back and send it again.", &s)
		case err != nil:
			a.backupsDone(w, r, s, err, "")
		default:
			http.Redirect(w, r, backupRow{Backup: b}.URL(), http.StatusSeeOther)
		}
	})
}

// readBackupForm reads the form that sends a backup's file.
func (a *Admin) readBackupForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) (backups.Backup, error) {
	none := badEdit(http.StatusBadRequest, "no_file", "Choose a backup's file first.")
	r.Body = http.MaxBytesReader(w, a.unhurried(w, r.Body), backups.MaxUpload+maxFormBytes)
	form, err := r.MultipartReader()
	if err != nil {
		return backups.Backup{}, errNoCSRF
	}
	trusted := false
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			if !trusted {
				err = errNoCSRF
			} else {
				err = none
			}
		}
		if err != nil {
			return backups.Backup{}, err
		}
		switch part.FormName() {
		case csrfField:
			got, err := io.ReadAll(io.LimitReader(part, 256))
			if err != nil {
				return backups.Backup{}, err
			}
			trusted = sameToken(string(got), s)
		case "backup":
			if !trusted {
				return backups.Backup{}, errNoCSRF
			}
			if part.FileName() == "" {
				return backups.Backup{}, none
			}
			return a.copies.Add(r.Context(), part, part.FileName())
		}
	}
}

// apiDataBackup is a backup in the API.
type apiDataBackup struct {
	File   string    `json:"file"`
	Kind   string    `json:"kind"`
	MadeAt time.Time `json:"made_at"`
	Size   int64     `json:"size"`
}

func toAPIBackup(b backups.Backup) apiDataBackup {
	return apiDataBackup{File: b.Name, Kind: string(b.Kind), MadeAt: b.At.UTC().Truncate(time.Second), Size: b.Size}
}

// apiWithBackups serves fn where the server keeps backups.
func (a *Admin) apiWithBackups(fn signedInFn) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		if a.copies == nil {
			apiError(w, http.StatusNotFound, "not_found", "This server keeps no backups.")
			return
		}
		fn(w, r, s)
	}
}

// apiListBackups lists the backups, the newest first.
func (a *Admin) apiListBackups(w http.ResponseWriter, _ *http.Request, _ store.AdminSession) {
	all, err := a.copies.List()
	if a.editAnswer(w, dataBackupError(err)) {
		return
	}
	out := make([]apiDataBackup, len(all))
	for i, b := range all {
		out[i] = toAPIBackup(b)
	}
	writeJSON(w, http.StatusOK, out)
}

// apiMakeBackup makes a backup now.
func (a *Admin) apiMakeBackup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	b, err := a.copies.Make(r.Context())
	if a.editAnswer(w, dataBackupError(err)) {
		return
	}
	writeJSON(w, http.StatusCreated, toAPIBackup(b))
}

// apiDownloadBackup sends a backup's file.
func (a *Admin) apiDownloadBackup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	b, err := a.copies.Get(r.PathValue("file"))
	if err == nil {
		err = a.sendBackup(w, r, b)
	}
	a.editAnswer(w, dataBackupError(err))
}

// apiDeleteBackup deletes a backup.
func (a *Admin) apiDeleteBackup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if a.editAnswer(w, dataBackupError(a.copies.Delete(r.PathValue("file")))) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiRestoreBackup puts a backup back, for which the server starts again.
func (a *Admin) apiRestoreBackup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	b, err := a.copies.Get(r.PathValue("file"))
	if err == nil {
		err = a.copies.Restore(r.Context(), b)
	}
	if a.editAnswer(w, dataBackupError(err)) {
		return
	}
	writeJSON(w, http.StatusAccepted, toAPIBackup(b))
}
