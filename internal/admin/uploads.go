// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Files uploaded in the admin: playlist files on the Sources page (D156),
// guides' files on the Guides page (D159), and logo packs on the Logos page
// (D184). Each is kept in a folder of its own, which the server names, in a
// folder of the data directory for its kind. The address of the source or
// the guide that reads one is the file's path, so that it is read as any
// file on the server is.

// The data directory's folders of uploaded files.
const (
	PlaylistsFolder = "playlists"
	GuidesFolder    = "guides"
	LogoPacksFolder = "logo-packs"
)

const (
	// maxUpload is the largest file that a form takes, at first: as much
	// as a read of a playlist takes, and a guide gzipped well within its
	// read's.
	maxUpload = 256 << 20
	// uploadStall is how long a form that sends a file may send nothing,
	// and what it has to begin with, as every request's body has.
	uploadStall = time.Minute
	// uploadRate is how many bytes a second such a form sends on average,
	// at least, once that time is up.
	uploadRate = 32 << 10
	// uploadsKept is how long an uploaded file that nothing reads is kept,
	// for a form that was tested or refused and is sent again.
	uploadsKept = 24 * time.Hour
)

// uploadName is the name of an uploaded file's folder.
var uploadName = regexp.MustCompile(`^[0-9a-f]{16}$`)

// uploadKind is a kind of file that a form uploads, and what its messages
// call it.
type uploadKind struct {
	folder   string // in the data directory
	file     string // the form's file field
	again    string // the form's field that sends an earlier upload again
	noun     string // the file, as the messages call it
	fallback string // a file's name when the browser gives none to keep
	gzip     bool   // a gzipped file is taken
	zip      bool   // it is a ZIP file, rather than text
	notIt    string // why a file of another kind is refused
	notBoth  string // why an address and a new file are refused together
	none     string // why a server without the folder takes none
	// addresses lists the addresses that read files of this kind, and
	// fails when one cannot be read, since it may be one.
	addresses func(a *Admin, ctx context.Context) ([]string, error)
}

var playlistFiles = uploadKind{
	folder:    PlaylistsFolder,
	file:      "playlist_file",
	again:     "playlist_upload",
	noun:      "playlist file",
	fallback:  "playlist.m3u",
	notIt:     "This file is not a playlist: an M3U playlist is text.",
	notBoth:   "Give the playlist's address or a playlist file, not both.",
	none:      "This server takes no playlist files. Give the playlist's address, or the path of a playlist file on this server.",
	addresses: (*Admin).sourceAddresses,
}

var guideFiles = uploadKind{
	folder:    GuidesFolder,
	file:      "guide_file",
	again:     "guide_upload",
	noun:      "guide's file",
	fallback:  "guide.xml",
	gzip:      true,
	notIt:     "This file is not a guide: an XMLTV guide is XML, gzipped or not.",
	notBoth:   "Give the guide's address or a guide's file, not both.",
	none:      "This server takes no guides' files. Give the guide's address, or the path of a guide's file on this server.",
	addresses: (*Admin).guideAddresses,
}

var packFiles = uploadKind{
	folder:    LogoPacksFolder,
	file:      "pack_file",
	again:     "pack_upload",
	noun:      "logo pack",
	fallback:  "logos.zip",
	zip:       true,
	notIt:     "This file is not a ZIP file. Overscan reads no RAR, 7z or tar files: unpack it, and make a ZIP of the pictures.",
	none:      "This server takes no logo packs, since it has no data folder to keep them in.",
	addresses: (*Admin).packAddresses,
}

func (a *Admin) sourceAddresses(ctx context.Context) ([]string, error) {
	srcs, err := a.store.Sources(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range srcs {
		settings, err := a.store.SourceSettings(ctx, s.ID)
		switch {
		case errors.Is(err, store.ErrNoAddress):
			continue
		case err != nil:
			return nil, err
		}
		out = append(out, settings.URL)
	}
	return out, nil
}

func (a *Admin) guideAddresses(ctx context.Context) ([]string, error) {
	guides, err := a.store.Guides(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range guides {
		settings, err := a.store.GuideSettings(ctx, g.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, settings.Address)
	}
	return out, nil
}

// packAddresses lists the paths of the logo packs' files.
func (a *Admin) packAddresses(ctx context.Context) ([]string, error) {
	packs, err := a.store.LogoPacks(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range packs {
		out = append(out, a.packPath(p.File))
	}
	return out, nil
}

// UseUploads gives the admin the data directory, in whose folders it keeps
// uploaded files; without one, its forms take none. A relative directory
// is taken from where the server runs now: a file's address must be an
// absolute path.
func (a *Admin) UseUploads(dataDir string) {
	if abs, err := filepath.Abs(dataDir); err == nil && dataDir != "" {
		dataDir = abs
	}
	a.uploads = dataDir
}

// uploadDir is the folder of uploaded files of a kind, "" for none.
func (a *Admin) uploadDir(k uploadKind) string {
	if a.uploads == "" {
		return ""
	}
	return filepath.Join(a.uploads, k.folder)
}

// upload is a file that a form uploaded.
type upload struct {
	Token string // the name of its folder
	Name  string // the file's name, as the browser gave it, made safe
	Size  int64
	Path  string
}

// SizeText says the file's size.
func (u upload) SizeText() string {
	if u.Size < 1<<20 {
		return fmt.Sprintf("%d KB", (u.Size+1023)>>10)
	}
	return sizeText(u.Size)
}

// uploadForm is what a form that may send a file sends at most: the file,
// and the rest of the form.
func (a *Admin) uploadForm() int64 { return a.uploadLimit + maxFormBytes }

func (a *Admin) tooLarge(k uploadKind) error {
	return badEdit(http.StatusRequestEntityTooLarge, "file_too_large", "The %s is larger than %s.", k.noun, sizeText(a.uploadLimit))
}

// unhurriedBody moves the deadline of a request's body forward while the
// body arrives, so that a large file has the time that it takes on a slow
// line. A sender that stops is still cut, and so is one that only trickles.
type unhurriedBody struct {
	io.ReadCloser
	rc       *http.ResponseController
	stall    time.Duration
	started  time.Time
	moved    time.Time // when the deadline was last moved
	received int64
}

// unhurried returns the body of a signed-in request that may send a file, w
// being its answer. Until the sign-in is checked, the server's own deadline
// holds, so that no one else can hold a connection for longer.
func (a *Admin) unhurried(w http.ResponseWriter, body io.ReadCloser) io.ReadCloser {
	now := time.Now()
	return &unhurriedBody{ReadCloser: body, rc: http.NewResponseController(w), stall: a.uploadStall, started: now, moved: now}
}

func (b *unhurriedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.received += int64(n)
	now := time.Now()
	if err != nil || now.Sub(b.moved) < b.stall/10 {
		return n, err
	}
	b.moved = now
	until := now.Add(b.stall)
	if earned := b.started.Add(b.stall + time.Duration(b.received)*time.Second/uploadRate); earned.Before(until) {
		until = earned
	}
	_ = b.rc.SetReadDeadline(until) // a writer without deadlines, as in tests, has none to move
	return n, nil
}

// parseUploadForm reads a form that may send a file, keeping what the file
// sends beyond a little on disk rather than in memory.
func (a *Admin) parseUploadForm(r *http.Request, k uploadKind) error {
	if r.MultipartForm != nil {
		return nil
	}
	parse := r.ParseForm
	if isMultipart(r) {
		parse = func() error { return r.ParseMultipartForm(maxFormBytes) }
	}
	err := parse()
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return a.tooLarge(k)
	case err != nil:
		return badEdit(http.StatusBadRequest, "bad_form", "The form could not be read. Reload the page and try again.")
	}
	return nil
}

// formUpload returns the file of a kind that the form sends, or that an
// earlier send of it uploaded, and whether it sends a new one; none if it
// sends neither.
func (a *Admin) formUpload(r *http.Request, k uploadKind) (*upload, bool, error) {
	if r.MultipartForm != nil {
		// A form whose file field is left empty sends a part without a
		// name.
		if fh := r.MultipartForm.File[k.file]; len(fh) > 0 && fh[0].Filename != "" {
			u, err := a.keepUpload(r.Context(), k, fh[0])
			return u, true, err
		}
	}
	token := r.PostFormValue(k.again)
	if token == "" || a.uploads == "" || !uploadName.MatchString(token) {
		return nil, false, nil
	}
	u, err := a.findUpload(k, token)
	if err != nil {
		// Taken away since, as after a day unused: the form asks again.
		return nil, false, badEdit(http.StatusBadRequest, "upload_gone", "The %s that was uploaded before is no longer kept. Choose it again.", k.noun)
	}
	return u, false, nil
}

// findUpload finds an uploaded file by its folder's name.
func (a *Admin) findUpload(k uploadKind, token string) (*upload, error) {
	dir := filepath.Join(a.uploadDir(k), token)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			return &upload{Token: token, Name: e.Name(), Size: info.Size(), Path: filepath.Join(dir, e.Name())}, nil
		}
	}
	return nil, os.ErrNotExist
}

// keepUpload keeps an uploaded file in a folder of its own.
func (a *Admin) keepUpload(ctx context.Context, k uploadKind, fh *multipart.FileHeader) (*upload, error) {
	if a.uploads == "" {
		return nil, badEdit(http.StatusBadRequest, "no_uploads", "%s", k.none)
	}
	if fh.Size == 0 {
		return nil, badEdit(http.StatusBadRequest, "empty_file", "The %s is empty.", k.noun)
	}
	if fh.Size > a.uploadLimit {
		return nil, a.tooLarge(k)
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
	gzipped := n >= 2 && head[0] == 0x1f && head[1] == 0x8b
	zipped := n >= 4 && (string(head[:4]) == "PK\x03\x04" || string(head[:4]) == "PK\x05\x06") // the last of an empty one
	if k.zip && !zipped || !k.zip && !(k.gzip && gzipped) && strings.ContainsRune(string(head[:n]), 0) {
		return nil, badEdit(http.StatusBadRequest, "not_this_kind", "%s", k.notIt)
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	a.sweepUploads(ctx, k)
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	u := &upload{Token: hex.EncodeToString(b[:]), Name: uploadFileName(fh.Filename, k.fallback)}
	dir := filepath.Join(a.uploadDir(k), u.Token)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	u.Path = filepath.Join(dir, u.Name)
	fail := func(err error) (*upload, error) {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	out, err := os.OpenFile(u.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	u.Size, err = io.Copy(out, io.LimitReader(in, a.uploadLimit+1))
	if err == nil && u.Size > a.uploadLimit {
		err = a.tooLarge(k)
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
	a.log.Info("a file uploaded in the admin", "kind", k.folder, "file", u.Name, "bytes", u.Size)
	return u, nil
}

// uploadFileName makes the name that a browser gives an uploaded file safe
// to keep: its last part, of letters, digits and a few signs.
func uploadFileName(name, fallback string) string {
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
		return fallback
	}
	return name
}

// uploadOf returns the folder of the uploaded file of a kind that an
// address names, or "" if it names none.
func (a *Admin) uploadOf(k uploadKind, address string) string {
	root := a.uploadDir(k)
	if root == "" || !filepath.IsAbs(address) {
		return ""
	}
	dir := filepath.Dir(filepath.Clean(address))
	if filepath.Dir(dir) != filepath.Clean(root) || !uploadName.MatchString(filepath.Base(dir)) {
		return ""
	}
	return dir
}

// usedUploads returns the folders of the uploaded files of a kind that are
// read, and false if an address cannot be read, when it may be one of them.
func (a *Admin) usedUploads(ctx context.Context, k uploadKind) (map[string]bool, bool) {
	addresses, err := k.addresses(a, ctx)
	if err != nil {
		return nil, false
	}
	used := map[string]bool{}
	for _, address := range addresses {
		if dir := a.uploadOf(k, address); dir != "" {
			used[dir] = true
		}
	}
	return used, true
}

// dropUpload takes away an uploaded file that a source or a guide read
// before it changed or went, unless one reads it still.
func (a *Admin) dropUpload(ctx context.Context, k uploadKind, address string) {
	dir := a.uploadOf(k, address)
	if dir == "" {
		return
	}
	if used, ok := a.usedUploads(ctx, k); !ok || used[dir] {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		a.log.Warn("cannot take away an uploaded file that nothing reads", "kind", k.folder, "error", err)
		return
	}
	a.log.Info("an uploaded file that nothing reads was taken away", "kind", k.folder)
}

// sweepUploads takes away the uploaded files of a kind that nothing has
// read for a day: those of forms that were tested or refused and never
// sent again.
func (a *Admin) sweepUploads(ctx context.Context, k uploadKind) {
	root := a.uploadDir(k)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var old []string
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && e.IsDir() && uploadName.MatchString(e.Name()) && a.now().Sub(info.ModTime()) > uploadsKept {
			old = append(old, filepath.Join(root, e.Name()))
		}
	}
	if len(old) == 0 {
		return
	}
	used, ok := a.usedUploads(ctx, k)
	if !ok {
		return
	}
	for _, dir := range old {
		if !used[dir] {
			_ = os.RemoveAll(dir)
		}
	}
}

// takeUpload puts the form's file into an address: an address typed in
// the form wins over a file that an earlier send uploaded, and with a new
// file it is a mistake.
func takeUpload(address *string, u *upload, fresh bool, k uploadKind) error {
	if u == nil {
		return nil
	}
	if *address != "" {
		if fresh {
			return badEdit(http.StatusBadRequest, "address_and_file", "%s", k.notBoth)
		}
		return nil
	}
	*address = u.Path
	return nil
}

// formFile takes the file of a kind that a form sends, or sent before, into
// its address. err is that of reading the rest of the form, which comes
// first.
func (a *Admin) formFile(r *http.Request, k uploadKind, address *string, err error) (*upload, error) {
	u, fresh, uerr := a.formUpload(r, k)
	if err == nil {
		err = uerr
	}
	if err == nil {
		err = takeUpload(address, u, fresh, k)
	}
	return u, err
}
