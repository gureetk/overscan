// SPDX-License-Identifier: AGPL-3.0-or-later

// Package logopack reads logo packs (D184): ZIP files of channels' logos
// that the administrator uploads. It works out which of a pack's pictures is
// the logo of which channel from their names, and gives the picture cache
// the pictures that channels use.
//
// A pack is a file from outside, so nothing that it says of itself is
// trusted: its list of files is read within limits, a picture is read up to
// a limit whatever its size is said to be, and no path in it is ever used on
// the server's disk.
package logopack

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxPictures is how many pictures a pack holds at most.
	MaxPictures = 50_000
	// maxEntries is how many entries of any kind its list holds.
	maxEntries = 100_000
	// maxListBytes is how much of the file is read to list what it holds.
	maxListBytes = 12 << 20
	// maxPath is the longest path of a picture in a pack.
	maxPath = 512
	// MaxPictureBytes is the largest picture that is read from a pack, as
	// large as one that is fetched.
	MaxPictureBytes = 4 << 20
	// maxWebPBytes is the largest WebP picture, which devices are given as
	// it is.
	maxWebPBytes = 512 << 10
)

var (
	// ErrNotZIP is the error for a file that is no ZIP file, or a damaged
	// one.
	ErrNotZIP = errors.New("logopack: not a ZIP file that can be read")
	// ErrTooMany is the error for a pack of more files than Overscan reads.
	ErrTooMany = errors.New("logopack: too many files")
	// ErrNoPictures is the error for a pack without a picture that can be a
	// logo.
	ErrNoPictures = errors.New("logopack: no pictures")
	// ErrGone is the error for a picture that its pack does not hold any
	// more.
	ErrGone = errors.New("logopack: the pack does not hold this picture")
)

// Contents is what a pack holds.
type Contents struct {
	Pictures []Picture // by path
	SVG      int       // SVG files, which Overscan does not serve
	Large    int       // pictures that are too large
	Unread   int       // pictures that cannot be read, such as those behind a password
}

// Picture is a picture in a pack.
type Picture struct {
	// Path is where the pack holds it, without the folder that holds
	// everything, such as the one that GitHub puts around a repository.
	Path string
	// Folders is where the pack holds it, with that folder.
	Folders []string
	CRC     uint32 // of its content, as the pack says

	file *zip.File
}

// pictureKinds are the extensions of the pictures that a pack is read for.
var pictureKinds = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

// Pack is an open pack.
type Pack struct {
	Contents
	file io.Closer
}

// Open opens the pack in a file, and lists what it holds.
func Open(name string) (*Pack, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	p, err := read(f, info.Size())
	if err != nil {
		f.Close()
		return nil, err
	}
	p.file = f
	return p, nil
}

// Close closes the pack's file.
func (p *Pack) Close() error {
	if p.file == nil {
		return nil
	}
	return p.file.Close()
}

// listReader lets a ZIP reader read so much of a file to list what it
// holds, and then all of it.
type listReader struct {
	r    io.ReaderAt
	left int64
	open bool // the list has been read
}

func (l *listReader) ReadAt(p []byte, off int64) (int, error) {
	if !l.open {
		if l.left -= int64(len(p)); l.left < 0 {
			return 0, ErrTooMany
		}
	}
	return l.r.ReadAt(p, off)
}

// read lists what a pack holds.
func read(r io.ReaderAt, size int64) (*Pack, error) {
	list := &listReader{r: r, left: maxListBytes}
	z, err := zip.NewReader(list, size)
	if errors.Is(err, ErrTooMany) {
		return nil, ErrTooMany
	}
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // no path is used on disk
		return nil, fmt.Errorf("%w: %v", ErrNotZIP, err)
	}
	list.open = true
	if len(z.File) > maxEntries {
		return nil, ErrTooMany
	}
	p := &Pack{}
	seen := map[string]bool{}
	for _, f := range z.File {
		name, ok := cleanPath(f.Name)
		if strings.HasSuffix(name, "/") || clutter(name) {
			continue
		}
		ext := strings.ToLower(path.Ext(name))
		switch {
		case ext == ".svg":
			p.SVG++
			continue
		case !pictureKinds[ext]:
			continue
		case !ok || seen[name] || f.Flags&1 != 0 || f.Method != zip.Store && f.Method != zip.Deflate:
			p.Unread++
			continue
		case f.UncompressedSize64 > MaxPictureBytes || ext == ".webp" && f.UncompressedSize64 > maxWebPBytes:
			p.Large++
			continue
		}
		seen[name] = true
		if len(p.Pictures) == MaxPictures {
			return nil, ErrTooMany
		}
		parts := strings.Split(name, "/")
		p.Pictures = append(p.Pictures, Picture{Path: name, Folders: parts[:len(parts)-1], CRC: f.CRC32, file: f})
	}
	if len(p.Pictures) == 0 {
		return nil, ErrNoPictures
	}
	p.trim()
	sort.Slice(p.Pictures, func(i, j int) bool { return p.Pictures[i].Path < p.Pictures[j].Path })
	return p, nil
}

// cleanPath returns the path of an entry as a pack's pictures are named, and
// whether a picture may have it.
func cleanPath(name string) (string, bool) {
	name = strings.ToValidUTF8(name, "_")
	name = strings.ReplaceAll(name, `\`, "/") // as some Windows programs write it
	name = strings.TrimLeft(strings.TrimPrefix(name, "./"), "/")
	if name == "" || len(name) > maxPath || strings.IndexFunc(name, unicode.IsControl) >= 0 || !utf8.ValidString(name) {
		return name, false
	}
	for _, part := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return name, false
		}
	}
	return name, true
}

// clutter reports whether an entry is one that a computer adds by itself,
// such as the copies of files' properties that macOS makes.
func clutter(name string) bool {
	return strings.HasPrefix(name, "__MACOSX/") || strings.Contains(name, "/__MACOSX/") || strings.HasPrefix(path.Base(name), ".")
}

// trim takes the folder that holds every picture off their paths, so that a
// new version of a pack in a folder of another name keeps them.
func (p *Pack) trim() {
	top, _, ok := strings.Cut(p.Pictures[0].Path, "/")
	if !ok {
		return
	}
	for _, pic := range p.Pictures {
		if !strings.HasPrefix(pic.Path, top+"/") {
			return
		}
	}
	for i := range p.Pictures {
		p.Pictures[i].Path = p.Pictures[i].Path[len(top)+1:]
	}
}

// find returns the picture at a path.
func (p *Pack) find(at string) (Picture, bool) {
	i := sort.Search(len(p.Pictures), func(i int) bool { return p.Pictures[i].Path >= at })
	if i == len(p.Pictures) || p.Pictures[i].Path != at {
		return Picture{}, false
	}
	return p.Pictures[i], true
}

// Read returns the picture at a path, whose content had a CRC when it was
// chosen.
func (p *Pack) Read(at string, crc uint32) ([]byte, error) {
	pic, ok := p.find(at)
	if !ok || pic.CRC != crc {
		return nil, ErrGone
	}
	f, err := pic.file.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotZIP, err)
	}
	defer f.Close()
	var b bytes.Buffer
	if _, err := io.Copy(&b, io.LimitReader(f, MaxPictureBytes+1)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotZIP, err)
	}
	if b.Len() > MaxPictureBytes {
		return nil, fmt.Errorf("%w: a picture is larger than it says", ErrNotZIP)
	}
	return b.Bytes(), nil
}
