// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Playlist files uploaded on the Sources page (D156). Each is kept in a
// folder of its own, which the server names, in the data directory's
// playlists folder, and a source's address is the file's path there, so
// that it is read as any playlist file on the server is.

// PlaylistsFolder is the folder of the data directory that keeps uploaded
// playlist files.
const PlaylistsFolder = "playlists"

const (
	// maxPlaylistUpload is the largest playlist file that the form takes,
	// at first: as much as a read of a playlist takes.
	maxPlaylistUpload = 256 << 20
	// uploadsKept is how long a playlist file that no source uses is kept,
	// for a form that was tested or refused and is sent again.
	uploadsKept = 24 * time.Hour

	playlistField = "playlist_file"   // the form's file
	uploadField   = "playlist_upload" // a file that an earlier send of the form uploaded
)

// uploadName is the name of an uploaded playlist's folder.
var uploadName = regexp.MustCompile(`^[0-9a-f]{16}$`)

// UsePlaylists gives the admin the folder in which it keeps uploaded
// playlist files; without one, the Sources page takes no file.
func (a *Admin) UsePlaylists(dir string) { a.playlists = dir }

// playlistUpload is a playlist file that a form uploaded.
type playlistUpload struct {
	Token string // the name of its folder
	Name  string // the file's name, as the browser gave it, made safe
	Size  int64
	Path  string
}

// SizeText says the file's size.
func (u playlistUpload) SizeText() string {
	if u.Size < 1<<20 {
		return fmt.Sprintf("%d KB", (u.Size+1023)>>10)
	}
	return sizeText(u.Size)
}

// formPlaylist returns the playlist file that the form sends, or that an
// earlier send of it uploaded, and whether it sends a new one; none if it
// sends neither.
func (a *Admin) formPlaylist(r *http.Request) (*playlistUpload, bool, error) {
	if r.MultipartForm != nil {
		// A form whose file field is left empty sends a part without a
		// name.
		if fh := r.MultipartForm.File[playlistField]; len(fh) > 0 && fh[0].Filename != "" {
			u, err := a.keepPlaylist(r.Context(), fh[0])
			return u, true, err
		}
	}
	token := r.PostFormValue(uploadField)
	if token == "" || a.playlists == "" || !uploadName.MatchString(token) {
		return nil, false, nil
	}
	u, err := a.upload(token)
	if err != nil {
		// Taken away since, as after a day unused: the form asks again.
		return nil, false, badEdit(http.StatusBadRequest, "upload_gone", "The playlist file that was uploaded before is no longer kept. Choose it again.")
	}
	return u, false, nil
}

// upload finds an uploaded playlist by its folder's name.
func (a *Admin) upload(token string) (*playlistUpload, error) {
	dir := filepath.Join(a.playlists, token)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			return &playlistUpload{Token: token, Name: e.Name(), Size: info.Size(), Path: filepath.Join(dir, e.Name())}, nil
		}
	}
	return nil, os.ErrNotExist
}

// keepPlaylist keeps an uploaded playlist file in a folder of its own.
func (a *Admin) keepPlaylist(ctx context.Context, fh *multipart.FileHeader) (*playlistUpload, error) {
	if a.playlists == "" {
		return nil, badEdit(http.StatusBadRequest, "no_uploads", "This server takes no playlist files. Give the playlist's address, or the path of a playlist file on this server.")
	}
	if fh.Size == 0 {
		return nil, badEdit(http.StatusBadRequest, "empty_playlist", "The playlist file is empty.")
	}
	if fh.Size > a.playlistLimit {
		return nil, a.tooLarge()
	}
	in, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	head := make([]byte, 4096)
	n, err := io.ReadFull(in, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if strings.ContainsRune(string(head[:n]), 0) {
		return nil, badEdit(http.StatusBadRequest, "not_a_playlist", "This file is not a playlist: an M3U playlist is text.")
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	a.sweepPlaylists(ctx)
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	u := &playlistUpload{Token: hex.EncodeToString(b[:]), Name: playlistFileName(fh.Filename)}
	dir := filepath.Join(a.playlists, u.Token)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	u.Path = filepath.Join(dir, u.Name)
	fail := func(err error) (*playlistUpload, error) {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	out, err := os.OpenFile(u.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	u.Size, err = io.Copy(out, io.LimitReader(in, a.playlistLimit+1))
	if err == nil && u.Size > a.playlistLimit {
		err = a.tooLarge()
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(err)
	}
	a.log.Info("a playlist file uploaded in the admin", "file", u.Name, "bytes", u.Size)
	return u, nil
}

// playlistFileName makes the name that a browser gives an uploaded file
// safe to keep: its last part, of letters, digits and a few signs.
func playlistFileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if b.Len() >= 80 {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("._-+()", r):
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	name = strings.TrimLeft(b.String(), ".")
	if name == "" {
		return "playlist.m3u"
	}
	return name
}

// uploadOf returns the folder of the uploaded playlist that a source's
// address names, or "" if it names none.
func (a *Admin) uploadOf(address string) string {
	if a.playlists == "" || !filepath.IsAbs(address) {
		return ""
	}
	dir := filepath.Dir(filepath.Clean(address))
	if filepath.Dir(dir) != filepath.Clean(a.playlists) || !uploadName.MatchString(filepath.Base(dir)) {
		return ""
	}
	return dir
}

// usedPlaylists returns the folders of the uploaded playlists that sources
// read, and false if a source's address cannot be read, when it may be
// one of them.
func (a *Admin) usedPlaylists(ctx context.Context) (map[string]bool, bool) {
	srcs, err := a.store.Sources(ctx)
	if err != nil {
		return nil, false
	}
	used := map[string]bool{}
	for _, s := range srcs {
		settings, err := a.store.SourceSettings(ctx, s.ID)
		switch {
		case errors.Is(err, store.ErrNoAddress):
			continue
		case err != nil:
			return nil, false
		}
		if dir := a.uploadOf(settings.URL); dir != "" {
			used[dir] = true
		}
	}
	return used, true
}

// dropPlaylist takes away an uploaded playlist that a source read before
// it changed or went, unless a source reads it still.
func (a *Admin) dropPlaylist(ctx context.Context, address string) {
	dir := a.uploadOf(address)
	if dir == "" {
		return
	}
	if used, ok := a.usedPlaylists(ctx); !ok || used[dir] {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		a.log.Warn("cannot take away an uploaded playlist file that no source reads", "error", err)
		return
	}
	a.log.Info("an uploaded playlist file that no source reads was taken away")
}

// sweepPlaylists takes away the uploaded playlists that no source has read
// for a day: those of forms that were tested or refused and never sent
// again.
func (a *Admin) sweepPlaylists(ctx context.Context) {
	entries, err := os.ReadDir(a.playlists)
	if err != nil {
		return
	}
	var old []string
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && e.IsDir() && uploadName.MatchString(e.Name()) && a.now().Sub(info.ModTime()) > uploadsKept {
			old = append(old, filepath.Join(a.playlists, e.Name()))
		}
	}
	if len(old) == 0 {
		return
	}
	used, ok := a.usedPlaylists(ctx)
	if !ok {
		return
	}
	for _, dir := range old {
		if !used[dir] {
			_ = os.RemoveAll(dir)
		}
	}
}

// uploadForm is what a form of a source may send: a playlist file, and the
// rest of the form.
func (a *Admin) uploadForm() int64 { return a.playlistLimit + maxFormBytes }

func (a *Admin) tooLarge() error {
	return badEdit(http.StatusRequestEntityTooLarge, "playlist_too_large", "The playlist file is larger than %s.", sizeText(a.playlistLimit))
}

// parseUploadForm reads a form of a source, keeping what a playlist file
// sends beyond a little on disk rather than in memory.
func (a *Admin) parseUploadForm(r *http.Request) error {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "multipart/form-data" || r.MultipartForm != nil {
		return nil
	}
	err := r.ParseMultipartForm(maxFormBytes)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return a.tooLarge()
	case err != nil:
		return badEdit(http.StatusBadRequest, "bad_form", "The form could not be read. Reload the page and try again.")
	}
	return nil
}

// sourcePlaylist takes the playlist file that a form of an M3U source sends
// into its settings. err is formSettings', which comes first.
func (a *Admin) sourcePlaylist(r *http.Request, settings *source.Settings, err error) (*playlistUpload, error) {
	if settings.Type != source.TypeM3U {
		return nil, err
	}
	up, fresh, uerr := a.formPlaylist(r)
	if err == nil {
		err = uerr
	}
	if err == nil {
		err = withPlaylist(settings, up, fresh)
	}
	return up, err
}

// withPlaylist puts the form's playlist file in the settings of an M3U
// source; an address typed in the form wins over one that an earlier send
// uploaded, and with a new file it is a mistake.
func withPlaylist(settings *source.Settings, u *playlistUpload, fresh bool) error {
	if u == nil || settings.Type != source.TypeM3U {
		return nil
	}
	if settings.URL != "" {
		if fresh {
			return badEdit(http.StatusBadRequest, "address_and_file", "Give the playlist's address or a playlist file, not both.")
		}
		return nil
	}
	settings.URL = u.Path
	return nil
}
