// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// partSource serves an HLS stream whose segments are parts of one file, from
// a server that knows no parts of whole.ts.
type partSource struct {
	*httptest.Server
	mu     sync.Mutex
	ranges map[string][]string // each request's Range, by path
}

// partFile stands for a file of segments. It looks like text, as subtitles
// do.
const partFile = "0123456789abcdefghijklmnopqrstuvwxyz"

// hiddenList is a playlist that its source lists as a part of a file, and
// does not say is a playlist. It holds a character that text does not.
const hiddenList = "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\x01\nhttp://hidden.example/secret/1.ts\n"

func newPartSource(t *testing.T) *partSource {
	s := &partSource{ranges: map[string][]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.ranges[r.URL.Path] = append(s.ranges[r.URL.Path], r.Header.Get("Range"))
		s.mu.Unlock()
		switch r.URL.Path {
		case "/master.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nlist\n")
		case "/list":
			w.Header().Set("Content-Type", "text/plain")
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader("#EXTM3U\n#EXT-X-TARGETDURATION:4\n"+
				"#EXT-X-MAP:URI=\"init.ts\",BYTERANGE=\"5@0\"\n"+
				"#EXTINF:4,\n#EXT-X-BYTERANGE:10@0\none.ts\n#EXTINF:4,\n#EXT-X-BYTERANGE:10@10\none.ts\n"+
				"#EXTINF:4,\n#EXT-X-BYTERANGE:10@0\nwhole.ts\n#EXTINF:4,\nplain.ts\n"+
				"#EXTINF:4,\n#EXT-X-BYTERANGE:40@20\nhidden\n#EXTINF:4,\n#EXT-X-BYTERANGE:40@20\npacked\n"))
		case "/hidden":
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(hiddenList))
		case "/packed":
			// Compressed, though the hub did not ask for that.
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Encoding", "gzip")
			var packed bytes.Buffer
			zw := gzip.NewWriter(&packed)
			_, _ = io.WriteString(zw, hiddenList)
			_ = zw.Close()
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(packed.Bytes()))
		case "/whole.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = io.WriteString(w, partFile)
		default:
			w.Header().Set("Content-Type", "video/mp2t")
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(partFile))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// asked returns the parts that path was asked for since the last time, in
// order.
func (s *partSource) asked(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := strings.Join(s.ranges[path], " ")
	delete(s.ranges, path)
	return got
}

// getPart asks for a part of an address, as a player does.
func getPart(t *testing.T, address, part string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", part)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// A player gets the parts of a file that a playlist lists as its segments,
// since it cannot play the whole file for each of them.
func TestSegmentsThatArePartsOfAFile(t *testing.T) {
	src := newPartSource(t)
	h := newHarnessWith(t, 0, src.URL, []string{"/master.m3u8"})
	list := h.front.URL + resourceLine.FindString(body(t, get(t, h.link(7, "master.m3u8"))))
	playlist := body(t, get(t, list))
	lines := regexp.MustCompile(`(?m)^/live/.*$`).FindAllString(playlist, -1)
	init := uriAttr.FindStringSubmatch(playlist)
	if len(lines) != 6 || lines[0] != lines[1] || init == nil {
		t.Fatalf("playlist:\n%s", playlist)
	}
	one, whole, plain := h.front.URL+lines[0], h.front.URL+lines[2], h.front.URL+lines[3]
	hidden, packed := h.front.URL+lines[4], h.front.URL+lines[5]
	src.asked("/list")

	for _, c := range []struct {
		name, address, path, part string
		asked                     string
		status                    int
		contentRange, body        string
	}{
		{"a segment", one, "/one.ts", "bytes=10-19", "bytes=0-1023 bytes=10-19", 206, "bytes 10-19/36", partFile[10:20]},
		{"the next segment of its file", one, "/one.ts", "bytes=20-29", "bytes=20-29", 206, "bytes 20-29/36", partFile[20:30]},
		{"the first of a file", h.front.URL + init[1], "/init.ts", "bytes=0-4", "bytes=0-1023 bytes=0-4", 206, "bytes 0-4/36", partFile[:5]},
		{"a segment of a server that knows no parts", whole, "/whole.ts", "bytes=0-9", "bytes=0-1023 ", 200, "", partFile},
		{"the next segment of that server's", whole, "/whole.ts", "bytes=10-19", "", 200, "", partFile},
	} {
		resp := getPart(t, c.address, c.part)
		if got := body(t, resp); resp.StatusCode != c.status || got != c.body || resp.Header.Get("Content-Range") != c.contentRange {
			t.Errorf("%s: %s, %q, %q", c.name, resp.Status, resp.Header.Get("Content-Range"), got)
		}
		if got := src.asked(c.path); got != c.asked {
			t.Errorf("%s: the source was asked for %q, want %q", c.name, got, c.asked)
		}
	}

	// Of anything else, and by any other range, the player gets all: a part
	// of a playlist would show the source's addresses.
	for _, c := range []struct{ name, address, part, asked, body string }{
		{"a playlist", list, "bytes=30-", "/list", playlist},
		{"a segment that is a file", plain, "bytes=10-19", "/plain.ts", partFile},
		{"two parts at once", one, "bytes=0-4,10-14", "/one.ts", partFile},
	} {
		resp := getPart(t, c.address, c.part)
		if got := body(t, resp); resp.StatusCode != http.StatusOK || got != c.body {
			t.Errorf("%s: %s, %q", c.name, resp.Status, got)
		}
		if got := src.asked(c.asked); got != "" {
			t.Errorf("%s: the source was asked for %q", c.name, got)
		}
	}

	// Nor does a source that lists a playlist as a part of a file have the
	// hub pass on its addresses.
	for _, address := range []string{hidden, packed} {
		for _, part := range []string{"bytes=0-", "bytes=20-59", "bytes=50-", "bytes=52-60", "bytes=-20"} {
			resp := getPart(t, address, part)
			if got := body(t, resp); resp.StatusCode != http.StatusOK || strings.Contains(got, "secret") || !resourceLine.MatchString(got) {
				t.Errorf("%s of a playlist: %s, %q", part, resp.Status, got)
			}
		}
	}

	// A part that the file does not have says nothing of the channel.
	resp := getPart(t, one, "bytes=99-")
	body(t, resp)
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable || resp.Header.Get("Content-Range") != "bytes */36" {
		t.Errorf("a part past the end: %s, %q", resp.Status, resp.Header.Get("Content-Range"))
	}
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	if len(h.hub.failing) != 0 {
		t.Error("a part past the end marks its channel as failing")
	}
}
