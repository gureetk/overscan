// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// entry is a file to put in a ZIP.
type entry struct {
	name string
	body string
	// edit changes the entry's header, whose sizes and CRC are then taken as
	// they are.
	edit func(h *zip.FileHeader)
}

func makeZIP(t testing.TB, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := flate.NewWriter(nil, flate.BestCompression)
	for _, e := range entries {
		var packed bytes.Buffer
		h := &zip.FileHeader{Name: e.name}
		if e.body != "" {
			f.Reset(&packed)
			_, _ = f.Write([]byte(e.body))
			f.Close()
			h.Method, h.CRC32 = zip.Deflate, crc32.ChecksumIEEE([]byte(e.body))
			h.UncompressedSize64, h.CompressedSize64 = uint64(len(e.body)), uint64(packed.Len())
		}
		if e.edit != nil {
			e.edit(h)
		}
		w, err := z.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		if packed.Len() > 0 {
			if _, err := w.Write(packed.Bytes()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func readZIP(b []byte) (*Pack, error) { return read(bytes.NewReader(b), int64(len(b))) }

// TestRead lists a pack with all that a pack can hold beside its pictures.
func TestRead(t *testing.T) {
	p, err := readZIP(makeZIP(t,
		entry{name: "logos-main/"},
		entry{name: "logos-main/README.md", body: "Logos"},
		entry{name: "logos-main/uk/granite-news-uk.png", body: "granite"},
		entry{name: `logos-main\uk\harbour.JPG`, body: "harbour"},
		entry{name: "logos-main/uk/maple.gif", body: "maple"},
		entry{name: "logos-main/uk/maple.gif", body: "another of that name"},
		entry{name: "logos-main/uk/quiet.webp", body: "quiet"},
		entry{name: "logos-main/uk/quiet.svg", body: "<svg/>"},
		entry{name: "logos-main/uk/.hidden.png", body: "hidden"},
		entry{name: "__MACOSX/logos-main/uk/._granite-news-uk.png", body: "properties"},
		entry{name: "logos-main/../../../etc/passwd.png", body: "outside"},
		entry{name: "logos-main/uk/locked.png", body: "locked", edit: func(h *zip.FileHeader) { h.Flags |= 1 }},
		entry{name: "logos-main/uk/odd.png", body: "odd", edit: func(h *zip.FileHeader) { h.Method = 14 }},
		entry{name: "logos-main/uk/line\nbreak.png", body: "line"},
		entry{name: "logos-main/uk/large.png", body: "large", edit: func(h *zip.FileHeader) { h.UncompressedSize64 = MaxPictureBytes + 1 }},
		entry{name: "logos-main/uk/large.webp", body: "large", edit: func(h *zip.FileHeader) { h.UncompressedSize64 = maxWebPBytes + 1 }},
		entry{name: "/logos-main/caf\xe9.png", body: "not UTF-8"},
	))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, pic := range p.Pictures {
		paths = append(paths, pic.Path)
		if pic.Folders[0] != "logos-main" {
			t.Errorf("%s is in %v", pic.Path, pic.Folders)
		}
	}
	want := []string{"caf_.png", "uk/granite-news-uk.png", "uk/harbour.JPG", "uk/maple.gif", "uk/quiet.webp"}
	if !reflect.DeepEqual(paths, want) || p.SVG != 1 || p.Large != 2 || p.Unread != 5 {
		t.Errorf("pictures %q, %d SVG, %d large, %d unread", paths, p.SVG, p.Large, p.Unread)
	}
	for at, body := range map[string]string{"uk/granite-news-uk.png": "granite", "uk/harbour.JPG": "harbour", "uk/maple.gif": "maple"} {
		sum := crc32.ChecksumIEEE([]byte(body))
		if got, err := p.Read(at, sum); err != nil || string(got) != body {
			t.Errorf("%s: %q, %v", at, got, err)
		}
		if _, err := p.Read(at, sum+1); !errors.Is(err, ErrGone) {
			t.Errorf("%s with other content: %v", at, err)
		}
	}
	for _, at := range []string{"", "uk", "uk/nothing.png", "logos-main/uk/maple.gif", "zz.png"} {
		if _, err := p.Read(at, 0); !errors.Is(err, ErrGone) {
			t.Errorf("%q: %v", at, err)
		}
	}
}

// TestReadTwoFolders keeps the folders of a pack without one around it all.
func TestReadTwoFolders(t *testing.T) {
	for want, names := range map[string][]string{"a/1.png": {"a/1.png", "b/2.png"}, "1.png": {"a/1.png", "a/b/2.png"}, "0.png": {"0.png", "a/b/2.png"}} {
		var es []entry
		for _, n := range names {
			es = append(es, entry{name: n, body: n})
		}
		p, err := readZIP(makeZIP(t, es...))
		if err != nil || p.Pictures[0].Path != want {
			t.Errorf("%v: %v, %v", names, p, err)
		}
	}
}

// TestReadRefuses checks the files that are no packs, and the packs that
// say what is not so.
func TestReadRefuses(t *testing.T) {
	good := makeZIP(t, entry{name: "a.png", body: strings.Repeat("a", 5000)})
	many := make([]entry, maxEntries+1)
	for i := range many {
		many[i].name = fmt.Sprintf("%d.txt", i)
	}
	long := make([]entry, 30_000)
	for i := range long {
		long[i].name = fmt.Sprintf("%s%d.png", strings.Repeat("a", 480), i)
	}
	for name, tt := range map[string]struct {
		file []byte
		want error
	}{
		"nothing":                {nil, ErrNotZIP},
		"text":                   {[]byte(strings.Repeat("not a pack\n", 100)), ErrNotZIP},
		"cut short":              {good[:len(good)/2], ErrNotZIP},
		"no pictures":            {makeZIP(t, entry{name: "a.txt", body: "a"}, entry{name: "a.svg", body: "<svg/>"}), ErrNoPictures},
		"empty":                  {makeZIP(t), ErrNoPictures},
		"too many entries":       {makeZIP(t, many...), ErrTooMany},
		"a list that is too big": {makeZIP(t, long...), ErrTooMany},
	} {
		if _, err := readZIP(tt.file); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}

	// A picture that says it is small, and is not.
	p, err := readZIP(makeZIP(t, entry{name: "bomb.png", body: strings.Repeat("0", 32<<20), edit: func(h *zip.FileHeader) {
		h.UncompressedSize64 = 1000
	}}, entry{name: "lies.png", body: "one", edit: func(h *zip.FileHeader) { h.CRC32 = 7 }}))
	if err != nil {
		t.Fatal(err)
	}
	for _, pic := range p.Pictures {
		if b, err := p.Read(pic.Path, pic.CRC); !errors.Is(err, ErrNotZIP) {
			t.Errorf("%s: %d bytes, %v", pic.Path, len(b), err)
		}
	}
}

func TestOpen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pack.zip")
	if _, err := Open(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file that is not there: %v", err)
	}
	if err := os.WriteFile(file, makeZIP(t, entry{name: "a.png", body: "a"}), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := p.Read("a.png", p.Pictures[0].CRC); err != nil || string(b) != "a" {
		t.Errorf("%q, %v", b, err)
	}
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	if _, err := p.Read("a.png", p.Pictures[0].CRC); err == nil {
		t.Error("a pack that is closed was read")
	}
}

func TestAddress(t *testing.T) {
	a := Address(3, Picture{Path: "uk/granite news.png", CRC: 0xabc})
	if a != "pack:3/00000abc/uk/granite news.png" || !IsAddress(a) {
		t.Errorf("the address %q", a)
	}
	if pack, crc, at, ok := ParseAddress(a); !ok || pack != 3 || crc != 0xabc || at != "uk/granite news.png" {
		t.Errorf("%s names %d, %x, %q, %v", a, pack, crc, at, ok)
	}
	for _, bad := range []string{"", "pack:", "pack:3", "pack:3/00000abc", "pack:3/00000abc/", "pack:0/00000abc/a.png", "pack:-1/00000abc/a.png",
		"pack:3/abc/a.png", "pack:3/zzzzzzzz/a.png", "http://logos.example/a.png"} {
		if _, _, _, ok := ParseAddress(bad); ok {
			t.Errorf("%q was read", bad)
		}
	}
}

// FuzzRead checks that no file makes a pack that cannot be used: its
// pictures have paths that stay in it, are in order, and are read within
// the limit or not at all.
func FuzzRead(f *testing.F) {
	f.Add(makeZIP(f, entry{name: "a/b-uk.png", body: "b"}, entry{name: "a/c.svg", body: "<svg/>"}))
	f.Add(makeZIP(f, entry{name: `..\a.png`, body: "a"}, entry{name: "b.webp", body: "b"}))
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := readZIP(b)
		if err != nil {
			return
		}
		if len(p.Pictures) == 0 || len(p.Pictures) > MaxPictures {
			t.Fatalf("%d pictures", len(p.Pictures))
		}
		before := ""
		for i, pic := range p.Pictures {
			if pic.Path == "" || strings.HasPrefix(pic.Path, "/") || strings.Contains("/"+pic.Path+"/", "/../") || i > 0 && pic.Path <= before {
				t.Errorf("the path %q after %q", pic.Path, before)
			}
			before = pic.Path
			if pack, crc, at, ok := ParseAddress(Address(1, pic)); !ok || pack != 1 || crc != pic.CRC || at != pic.Path {
				t.Errorf("the address of %q is not read back", pic.Path)
			}
			if got, err := p.Read(pic.Path, pic.CRC); err == nil && (len(got) > MaxPictureBytes || crc32.ChecksumIEEE(got) != pic.CRC && pic.CRC != 0) {
				t.Errorf("%q gave %d bytes", pic.Path, len(got))
			}
		}
		newIndex(p.Pictures)
		Places(p.Pictures)
	})
}
