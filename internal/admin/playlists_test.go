// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// sendSourceForm sends a form of the Sources page as the page does, with
// a playlist file named name, or with the file field left empty if name
// is "".
func (ta *testAdmin) sendSourceForm(target string, form url.Values, name string, data []byte, cookie *http.Cookie, csrfHeader ...string) *httptest.ResponseRecorder {
	ta.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, vs := range form {
		for _, v := range vs {
			if err := mw.WriteField(k, v); err != nil {
				ta.t.Fatal(err)
			}
		}
	}
	fw, err := mw.CreateFormFile(playlistField, name)
	if err != nil {
		ta.t.Fatal(err)
	}
	_, _ = fw.Write(data)
	if err := mw.Close(); err != nil {
		ta.t.Fatal(err)
	}
	r := httptest.NewRequest("POST", target, &body)
	r.RemoteAddr = "192.0.2.10:40000"
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("HX-Request", "true")
	if len(csrfHeader) > 0 && csrfHeader[0] != "" {
		r.Header.Set("X-CSRF-Token", csrfHeader[0])
	}
	r.AddCookie(cookie)
	rec := httptest.NewRecorder()
	ta.handler.ServeHTTP(rec, r)
	return rec
}

var uploadedToken = regexp.MustCompile(`name="playlist_upload" value="([0-9a-f]{16})"`)

// A playlist file can be uploaded on the Sources page, kept in the data
// directory and read as a playlist file on the server is; a change of the
// source's playlist, or its deletion, takes the file away, and so does a
// day unused (D156).
func TestUploadPlaylist(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, f := ta.withSources()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), PlaylistsFolder)
	ta.UsePlaylists(dir)
	playlist := []byte("#EXTM3U\n#EXTINF:-1 group-title=\"News\",One\nhttp://192.0.2.1/live/one.ts\n")

	// A test of a file keeps it, and the form sends it again.
	rec := ta.sendSourceForm("/admin/sources", sourceFormValues(csrf, "name", "uploaded", "test", "1"), "My Channels.m3u", playlist, c)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || len(f.tested) != 1 {
		t.Fatalf("test: status %d, tested %+v\n%s", rec.Code, f.tested, body)
	}
	tested := f.tested[0].URL
	if filepath.Dir(filepath.Dir(tested)) != dir || filepath.Base(tested) != "My_Channels.m3u" {
		t.Errorf("tested %q, not a file in %s", tested, dir)
	}
	if data, err := os.ReadFile(tested); err != nil || !bytes.Equal(data, playlist) {
		t.Errorf("the kept file: %q, %v", data, err)
	}
	if info, err := os.Stat(tested); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the kept file's mode: %v, %v", info.Mode(), err)
	}
	mustContain(t, "the test", body, "The address works", "Nothing has been saved yet.", "Uploaded: My_Channels.m3u, 1 KB.",
		`enctype="multipart/form-data"`, `hx-encoding="multipart/form-data"`)
	if strings.Contains(body, `value="`+tested) {
		t.Error("the form shows the kept file's path as the address")
	}
	m := uploadedToken.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the form does not send the file again:\n%s", body)
	}
	if srcs, _ := ta.st.Sources(ctx); len(srcs) != 1 {
		t.Errorf("a test saved a source: %+v", srcs)
	}

	// Adding it, without the file again.
	rec = ta.sendSourceForm("/admin/sources", sourceFormValues(csrf, "name", "uploaded", "playlist_upload", m[1]), "", nil, c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Added uploaded.") {
		t.Fatalf("add: status %d\n%s", rec.Code, rec.Body)
	}
	id := ta.sourceID("uploaded")
	settings, err := ta.st.SourceSettings(ctx, id)
	if err != nil || settings.URL != tested {
		t.Fatalf("saved %q, %v; want %q", settings.URL, err, tested)
	}
	mustContain(t, "the list", rec.Body.String(), "file My_Channels.m3u")
	mustContain(t, "the source's page", ta.do("GET", fmt.Sprintf("/admin/sources/%d", id), nil, c).Body.String(),
		"Saved: file My_Channels.m3u.", "Or upload a playlist file")

	// Mistakes.
	for _, tc := range []struct {
		name   string
		form   url.Values
		file   string
		data   []byte
		status int
		text   string
	}{
		{"an address and a file", sourceFormValues(csrf, "name", "other", "url", secretAddress), "a.m3u", playlist, http.StatusBadRequest, "not both"},
		{"an empty file", sourceFormValues(csrf, "name", "other"), "a.m3u", nil, http.StatusBadRequest, "The playlist file is empty."},
		{"not text", sourceFormValues(csrf, "name", "other"), "a.m3u", []byte("\x1f\x8b\x08\x00\x00"), http.StatusBadRequest, "This file is not a playlist"},
		{"an upload that is no longer kept", sourceFormValues(csrf, "name", "other", "playlist_upload", "0123456789abcdef"), "", nil, http.StatusBadRequest, "no longer kept"},
		{"a name taken, with the file kept", sourceFormValues(csrf, "name", "uploaded"), "b.m3u", playlist, http.StatusConflict, "Uploaded: b.m3u"},
	} {
		rec := ta.sendSourceForm("/admin/sources", tc.form, tc.file, tc.data, c)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.text) {
			t.Errorf("%s: status %d, want %d with %q", tc.name, rec.Code, tc.status, tc.text)
		}
	}
	// A folder's name is never a path.
	rec = ta.sendSourceForm("/admin/sources", sourceFormValues(csrf, "name", "other", "playlist_upload", "../../etc"), "", nil, c)
	if rec.Code != http.StatusBadRequest || len(f.tested) != 1 {
		t.Errorf("a folder's name that climbs: status %d", rec.Code)
	}

	// A new file replaces the source's, whose folder goes.
	path := fmt.Sprintf("/admin/sources/%d", id)
	rec = ta.sendSourceForm(path, sourceFormValues(csrf, "name", "uploaded"), "second.m3u8", playlist, c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Saved uploaded.") {
		t.Fatalf("a new file: status %d\n%s", rec.Code, rec.Body)
	}
	second, _ := ta.st.SourceSettings(ctx, id)
	if filepath.Base(second.URL) != "second.m3u8" || second.URL == tested {
		t.Errorf("after a new file: %q", second.URL)
	}
	if _, err := os.Stat(filepath.Dir(tested)); !os.IsNotExist(err) {
		t.Errorf("the replaced file's folder is still there: %v", err)
	}
	// Saving without a file keeps it.
	ta.sendSourceForm(path, sourceFormValues(csrf, "name", "uploaded", "refresh", "3600"), "", nil, c)
	if kept, _ := ta.st.SourceSettings(ctx, id); kept.URL != second.URL {
		t.Errorf("saving without a file: %q", kept.URL)
	}

	// An upload unused for a day goes when the next one comes; one that a
	// source reads stays, however old.
	stale := filepath.Join(dir, "00000000000000aa")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	old := ta.clock.Add(-2 * uploadsKept)
	for _, d := range []string{stale, filepath.Dir(second.URL)} {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	ta.sendSourceForm("/admin/sources", sourceFormValues(csrf, "name", "third", "test", "1"), "third.m3u", playlist, c)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a day-old upload that no source reads is still there: %v", err)
	}
	if _, err := os.Stat(second.URL); err != nil {
		t.Errorf("the source's file went: %v", err)
	}

	// An address in place of the file, then the deletion of a source with
	// a file, take the files away.
	ta.do("POST", path, sourceFormValues(csrf, "name", "uploaded", "url", secretAddress), c)
	if now, _ := ta.st.SourceSettings(ctx, id); now.URL != secretAddress {
		t.Errorf("an address in place of the file: %q", now.URL)
	}
	if _, err := os.Stat(filepath.Dir(second.URL)); !os.IsNotExist(err) {
		t.Errorf("the file that the address replaced is still there: %v", err)
	}
	rec = ta.sendSourceForm(path, sourceFormValues(csrf, "name", "uploaded"), "fourth.m3u", playlist, c)
	fourth, _ := ta.st.SourceSettings(ctx, id)
	if rec.Code != http.StatusOK || filepath.Base(fourth.URL) != "fourth.m3u" {
		t.Fatalf("a file again: %d %q", rec.Code, fourth.URL)
	}
	ta.do("POST", path+"/delete", url.Values{"csrf": {csrf}}, c)
	if _, err := ta.st.SourceSettings(ctx, id); err == nil {
		t.Fatal("the source was not deleted")
	}
	if _, err := os.Stat(filepath.Dir(fourth.URL)); !os.IsNotExist(err) {
		t.Errorf("the deleted source's file is still there: %v", err)
	}
}

// A playlist file larger than the server takes is refused, whether the form
// is cut short or the file alone is too large, and a server without a
// folder for them takes none.
func TestUploadPlaylistLimits(t *testing.T) {
	ta := newTestAdmin(t)
	c, csrf, _ := ta.withSources()
	ta.playlistLimit = 1 << 10
	ta.handler = ta.Handler()
	dir := filepath.Join(t.TempDir(), PlaylistsFolder)
	ta.UsePlaylists(dir)
	line := "#EXTINF:-1,One\nhttp://192.0.2.1/live/one.ts\n"

	for _, tc := range []struct {
		size   int
		header string // htmx's header with the CSRF token
		text   string
	}{
		{2 << 10, "", "The playlist file is larger than 1 MB."},
		{maxFormBytes + 4<<10, csrf, "The playlist file is larger than 1 MB."},
		{maxFormBytes + 4<<10, "", "Its file is larger than this page takes."},
	} {
		data := []byte("#EXTM3U\n" + strings.Repeat(line, tc.size/len(line)))
		rec := ta.sendSourceForm("/admin/sources", sourceFormValues(csrf, "name", "big"), "big.m3u", data, c, tc.header)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), tc.text) {
			t.Errorf("%d bytes: status %d\n%s", len(data), rec.Code, rec.Body)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("refused files were kept: %v", entries)
	}

	ta.UsePlaylists("")
	rec := ta.sendSourceForm("/admin/sources", sourceFormValues(csrf, "name", "small"), "small.m3u", []byte("#EXTM3U\n"+line), c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "This server takes no playlist files.") {
		t.Errorf("without a folder: status %d", rec.Code)
	}
}
