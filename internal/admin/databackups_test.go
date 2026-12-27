// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/backups"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// withBackupKeeper signs in to an admin whose backups can be put back, and
// counts the server's restarts.
func (ta *testAdmin) withBackupKeeper() (c *http.Cookie, csrf string, restarts *int) {
	ta.t.Helper()
	restarts = new(int)
	ta.copies.UseRestart(func() { *restarts++ })
	ta.setPassword("correct horse")
	c, csrf = ta.signIn("correct horse")
	return c, csrf, restarts
}

func (ta *testAdmin) theBackups() []backups.Backup {
	ta.t.Helper()
	all, err := ta.copies.List()
	if err != nil {
		ta.t.Fatal(err)
	}
	return all
}

func TestBackupsPage(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, csrf, restarts := ta.withBackupKeeper()
	page := ta.do("GET", "/admin/settings/backups", nil, c).Body.String()
	mustContain(t, "at first", page, "No backups yet.", `<option value="never" selected>`, ta.copies.Dir())
	mustNotContain(t, "at first", page, `name="keep"`)

	hx := []string{"HX-Request", "true"}
	page = ta.do("POST", "/admin/settings/backups", url.Values{"csrf": {csrf}}, c, hx...).Body.String()
	all := ta.theBackups()
	if len(all) != 1 {
		t.Fatalf("%d backups, want 1", len(all))
	}
	b := all[0]
	at := "/admin/settings/backups/" + b.Name
	mustContain(t, "after making one", page, "Backed up, ", "By hand, ", at+`/download`)

	// Its page says what it holds; its file is a backup too.
	mustContain(t, "its page", ta.do("GET", at, nil, c).Body.String(), "0 sources, 1 person and 0 boxes", at+"/restore", "Everything that you changed since then is lost")
	rec := ta.do("GET", at+"/download", nil, c)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "SQLite format 3\x00") || rec.Header().Get("Content-Disposition") != "attachment; filename="+b.Name {
		t.Errorf("download: %d, %v", rec.Code, rec.Header())
	}

	// Another key's sources ask for their addresses again.
	other := secrets.NewRandomBox()
	ta.st.UseKey(other)
	if _, err := ta.st.AddSource(context.Background(), source.Settings{Name: "main", URL: "http://provider.example/main.m3u", MaxConnections: 1}); err != nil {
		t.Fatal(err)
	}
	locked, err := ta.copies.Make(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "another key", ta.do("GET", "/admin/settings/backups/"+locked.Name, nil, c).Body.String(), "The source asks for the address and login again")

	// Without htmx, a change goes back to the page.
	rec = ta.do("POST", at+"/delete", url.Values{"csrf": {csrf}}, c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/settings/backups" || len(ta.theBackups()) != 1 {
		t.Errorf("delete: %d to %q, %d left", rec.Code, rec.Header().Get("Location"), len(ta.theBackups()))
	}
	for _, path := range []string{at, at + "/download"} {
		if rec := ta.do("GET", path, nil, c); rec.Code != http.StatusNotFound {
			t.Errorf("%s after it was deleted: %d", path, rec.Code)
		}
	}

	left := "/admin/settings/backups/" + ta.theBackups()[0].Name
	if rec := ta.do("POST", left+"/burn", url.Values{"csrf": {csrf}}, c); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown action: %d", rec.Code)
	}
	rec = ta.do("POST", left+"/restore", url.Values{"csrf": {csrf}}, c, hx...)
	if rec.Code != http.StatusOK || *restarts != 1 || rec.Header().Get("HX-Replace-Url") != "/admin/settings/backups" {
		t.Errorf("restore: %d, %d restarts, %v", rec.Code, *restarts, rec.Header())
	}
	mustContain(t, "restore", rec.Body.String(), "Overscan starts again", `hx-get="/admin/settings/backups/restarted"`)
	if rec := ta.do("GET", "/admin/settings/backups/restarted", nil, c); rec.Code != http.StatusNoContent {
		t.Errorf("before it stopped: %d", rec.Code)
	}
	if all := ta.theBackups(); !slices.ContainsFunc(all, func(b backups.Backup) bool { return b.Kind == backups.BeforeRestore }) {
		t.Errorf("no backup from before the restore: %+v", all)
	}
}

func TestBackupThatCannotGoBack(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, restarts := ta.withBackupKeeper()
	if err := os.MkdirAll(ta.copies.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ta.copies.Dir(), "notes.db"), []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	page := ta.do("GET", "/admin/settings/backups/notes.db", nil, c).Body.String()
	mustContain(t, "its page", page, "This file is not a backup of Overscan, or it is damaged.", "/notes.db/delete")
	mustNotContain(t, "its page", page, "/notes.db/restore")
	rec := ta.do("POST", "/admin/settings/backups/notes.db/restore", url.Values{"csrf": {csrf}}, c)
	if rec.Code != http.StatusBadRequest || *restarts != 0 {
		t.Errorf("restore: %d, %d restarts", rec.Code, *restarts)
	}
}

func TestBackupScheduleForm(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, _ := ta.withBackupKeeper()
	set := func(form url.Values) (string, store.BackupSchedule) {
		t.Helper()
		form.Set("csrf", csrf)
		page := ta.do("POST", "/admin/settings/backups/schedule", form, c, "HX-Request", "true").Body.String()
		s, err := ta.st.BackupSchedule(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return page, s
	}
	page, got := set(url.Values{"every": {"night"}})
	if got != (store.BackupSchedule{Every: "night", Keep: 7}) {
		t.Errorf("set %+v", got)
	}
	mustContain(t, "nightly", page, "Overscan backs itself up every night at 4:00, and keeps the last 7 of those. It makes the first one now.", `<option value="7" selected>`)
	page, got = set(url.Values{"every": {"week"}, "keep": {"30"}})
	if got != (store.BackupSchedule{Every: "week", Keep: 30}) {
		t.Errorf("set %+v", got)
	}
	mustContain(t, "weekly", page, "every Monday at 4:00, and keeps the last 30 of those.")
	mustNotContain(t, "weekly", page, "the first one now")
	for _, bad := range []url.Values{{"every": {"hour"}}, {"every": {"week"}, "keep": {"0"}}, {"every": {"week"}, "keep": {"x"}}} {
		if page, now := set(bad); now != got || !strings.Contains(page, `role="alert"`) {
			t.Errorf("%v was taken: %+v", bad, now)
		}
	}
	page, _ = set(url.Values{"every": {"never"}, "keep": {"30"}})
	mustContain(t, "never", page, "Overscan makes no backups by itself.")
}

func TestUploadBackup(t *testing.T) {
	inZone(t, "UTC")
	ta := newTestAdmin(t)
	c, csrf, _ := ta.withBackupKeeper()
	made, err := ta.copies.Make(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ta.copies.Path(made))
	if err != nil {
		t.Fatal(err)
	}
	send := func(token, name string, data []byte, c *http.Cookie) (int, string, string) {
		t.Helper()
		rec := ta.sendFileForm("/admin/settings/backups/upload", "backup", url.Values{"csrf": {token}}, name, data, c)
		return rec.Code, rec.Header().Get("Location"), rec.Body.String()
	}
	code, to, _ := send(csrf, "overscan-20261101-040000.db", data, c)
	if code != http.StatusSeeOther || to != "/admin/settings/backups/uploaded-20261101-040000.db" {
		t.Errorf("a backup: %d to %q", code, to)
	}
	mustContain(t, "its page", ta.do("GET", to, nil, c).Body.String(), "Backup of Sunday 1 November 2026, 04:00", "From a file, ")

	if code, _, _ := send(csrf, "x.db", data, &http.Cookie{Name: CookieName, Value: strings.Repeat("a", 43)}); code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", code)
	}
	if code, _, _ := send("wrong", "x.db", data, c); code != http.StatusForbidden {
		t.Errorf("another token: %d", code)
	}
	if code, _, page := send(csrf, "x.db", []byte("text"), c); code != http.StatusBadRequest || !strings.Contains(page, "This file is not a backup of Overscan") {
		t.Errorf("a text: %d", code)
	}
	if code, _, page := send(csrf, "", nil, c); code != http.StatusBadRequest || !strings.Contains(page, "Choose a backup&#39;s file first.") {
		t.Errorf("no file: %d", code)
	}
	if n := len(ta.theBackups()); n != 2 {
		t.Errorf("%d backups, want 2", n)
	}
}

func TestBackupsOnHome(t *testing.T) {
	ta := newTestAdmin(t)
	c, _, _ := ta.withBackupKeeper()
	mustNotContain(t, "Home", ta.home(c), "back itself up", "was not put back")
	ta.copies.UseRestored(&store.Restored{Err: errors.New("schema 999")})
	mustContain(t, "Home", ta.home(c), "The backup was not put back")
	page := ta.do("GET", "/admin/settings/backups", nil, c).Body.String()
	mustContain(t, "the page", page, "The backup could not be opened")
	mustNotContain(t, "the page", page, "schema 999")
	ta.copies.UseRestored(&store.Restored{})
	mustNotContain(t, "Home", ta.home(c), "was not put back")
	mustContain(t, "the page", ta.do("GET", "/admin/settings/backups", nil, c).Body.String(), "The backup was put back ")
}

func TestBackupsAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, restarts := ta.withBackupKeeper()
	token := []string{"X-CSRF-Token", csrf}
	rec := ta.apiDo("POST", "backups", "", c, token...)
	var made struct {
		File, Kind string
		MadeAt     time.Time `json:"made_at"`
		Size       int64
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil || rec.Code != http.StatusCreated || made.Kind != "by_hand" || made.Size == 0 || made.MadeAt.IsZero() {
		t.Fatalf("made %d, %s, %v", rec.Code, rec.Body, err)
	}
	rec = ta.apiDo("GET", "backups", "", c)
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0]["file"] != made.File {
		t.Errorf("listed %s, %v", rec.Body, err)
	}
	rec = ta.apiDo("GET", "backups/"+made.File, "", c)
	if rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte("SQLite format 3\x00")) {
		t.Errorf("download: %d", rec.Code)
	}
	if rec := ta.apiDo("POST", "backups/"+made.File+"/restore", "", c, token...); rec.Code != http.StatusAccepted || *restarts != 1 {
		t.Errorf("restore: %d, %d restarts: %s", rec.Code, *restarts, rec.Body)
	}
	if rec := ta.apiDo("DELETE", "backups/"+made.File, "", c, token...); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d", rec.Code)
	}
	for _, req := range [][2]string{{"GET", ""}, {"DELETE", ""}, {"POST", "/restore"}} {
		apiErrorOf(t, ta.apiDo(req[0], "backups/"+made.File+req[1], "", c, token...), http.StatusNotFound, "not_found")
	}
	if kinds := ta.theBackups(); !slices.ContainsFunc(kinds, func(b backups.Backup) bool { return b.Kind == backups.BeforeRestore }) {
		t.Errorf("left %+v", kinds)
	}

	rec = ta.apiDo("PATCH", "settings", `{"backup_every": "week", "backup_keep": 12}`, c, token...)
	mustContain(t, "the settings", rec.Body.String(), `"backup_every": "week"`, `"backup_keep": 12`)
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"backup_every": "day"}`, c, token...), http.StatusBadRequest, "bad_backup_every")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"backup_keep": 101}`, c, token...), http.StatusBadRequest, "bad_backup_keep")
	// A number that the page does not offer shows on it all the same.
	mustContain(t, "the page", ta.do("GET", "/admin/settings/backups", nil, c).Body.String(), `<option value="12" selected>The last 12</option>`)
}
