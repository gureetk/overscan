// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// page is what a source could send in place of a stream: a web page.
const page = "<!doctype html><html><body><script>document.title = 'x'</script></body></html>"

// The hub passes on the types of video and sound, and of what streams are
// made of, and names everything else as bytes.
func TestContentType(t *testing.T) {
	for named, want := range map[string]string{
		"video/mp2t":                             "video/mp2t",
		"video/MP2T":                             "video/MP2T",
		"video/x-matroska":                       "video/x-matroska",
		`video/mp4; codecs="avc1.64001f"`:        `video/mp4; codecs="avc1.64001f"`,
		"video/mp2t; =broken":                    "video/mp2t",
		"audio/aac":                              "audio/aac",
		"audio/x-mpegurl":                        "audio/x-mpegurl",
		"application/vnd.apple.mpegurl":          "application/vnd.apple.mpegurl",
		"application/x-mpegURL":                  "application/x-mpegURL",
		"application/octet-stream":               "application/octet-stream",
		"application/mp4":                        "application/mp4",
		"text/vtt; charset=utf-8":                "text/vtt; charset=utf-8",
		"":                                       "application/octet-stream",
		"text/html":                              "application/octet-stream",
		"Text/HTML; charset=utf-8":               "application/octet-stream",
		"text/plain":                             "application/octet-stream",
		"text/xml":                               "application/octet-stream",
		"application/xhtml+xml":                  "application/octet-stream",
		"application/dash+xml":                   "application/octet-stream",
		"application/javascript":                 "application/octet-stream",
		"application/pdf":                        "application/octet-stream",
		"image/svg+xml":                          "application/octet-stream",
		"video/svg+xml":                          "application/octet-stream",
		"audio/xml":                              "application/octet-stream",
		"image/png":                              "application/octet-stream",
		"multipart/x-mixed-replace; boundary=xx": "application/octet-stream",
		"video":                                  "application/octet-stream",
		"video/":                                 "application/octet-stream",
		"video/mp2t, text/html":                  "application/octet-stream",
		"nonsense":                               "application/octet-stream",
	} {
		if got := contentType(named); got != want {
			t.Errorf("a source's %q is passed on as %q, want %q", named, got, want)
		}
	}
}

// notAPage checks that an answer of the hub's cannot be taken for a page by
// a browser, and that it names its content as want.
func notAPage(t *testing.T, what string, resp *http.Response, want string) {
	t.Helper()
	if got := resp.Header.Get("Content-Type"); got != want {
		t.Errorf("%s: the content type is %q, want %q", what, got, want)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("%s: X-Content-Type-Options is %q, want nosniff", what, got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'; media-src 'self'; form-action 'none'" {
		t.Errorf("%s: the content security policy is %q, want one that runs nothing", what, got)
	}
}

// A source that answers a channel's address with a web page, or with
// content that it does not name, does not have it served as a page from
// Overscan's address: not as a stream, and not as a segment of a playlist.
// What it names as video stays so.
func TestChannelIsNeverAPage(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, page)
	})
	mux.HandleFunc("/unnamed", func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Content-Type"] = nil // no header, and none made up from the content
		io.WriteString(w, page)
	})
	mux.HandleFunc("/video", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		w.Write(tsBurst(1, 9))
	})
	mux.HandleFunc("/list.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-mpegURL")
		io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\n/page\n#EXTINF:4.0,\n/video\n")
	})
	src := httptest.NewServer(mux)
	t.Cleanup(src.Close)
	h := newHarnessWith(t, 4, src.URL, []string{"/page", "/unnamed", "/video", "/list.m3u8"})

	for name, want := range map[string]string{
		"page":    "application/octet-stream",
		"unnamed": "application/octet-stream",
		"video":   "video/mp2t",
	} {
		resp := get(t, h.link(7, name))
		got := body(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("the channel %s: %s", name, resp.Status)
		}
		if name != "video" && got != page {
			t.Errorf("the channel %s: the player got %q, want what the source sent", name, got)
		}
		notAPage(t, "the channel "+name, resp, want)
	}

	// The playlist is the hub's own, and its segments are the source's.
	resp := get(t, h.link(8, "list.m3u8"))
	playlist := body(t, resp)
	notAPage(t, "the playlist", resp, "application/vnd.apple.mpegurl")
	segments := resourceLine.FindAllString(playlist, -1)
	if len(segments) != 2 {
		t.Fatalf("the playlist has %d segments, want 2: %q", len(segments), playlist)
	}
	for i, want := range []string{"application/octet-stream", "video/mp2t"} {
		resp := get(t, h.front.URL+segments[i])
		body(t, resp)
		notAPage(t, "segment "+segments[i], resp, want)
	}

	// An answer that refuses says so in plain text, as before.
	resp = get(t, h.front.URL+"/live/nothing.ts")
	body(t, resp)
	if resp.StatusCode != http.StatusForbidden || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("a link that is none: %s, %q", resp.Status, resp.Header.Get("Content-Type"))
	}
}

// A film's file that its source serves as a web page reaches the player as
// bytes, whole or a range of it, and a film served as video keeps its type.
func TestFilmIsNeverAPage(t *testing.T) {
	h := newItemHarness(t, 2)
	h.files.mu.Lock()
	h.files.fast = true
	h.files.mu.Unlock()
	link := h.itemLink(7, h.film)

	resp := ask(t, http.MethodGet, link, "")
	body(t, resp)
	notAPage(t, "a film", resp, "video/x-matroska")

	h.files.mu.Lock()
	h.files.named = "text/html; charset=utf-8"
	h.files.mu.Unlock()
	for _, rg := range []string{"", "bytes=100-199"} {
		resp := ask(t, http.MethodGet, link, rg)
		got := body(t, resp)
		if want := map[string]int{"": http.StatusOK, "bytes=100-199": http.StatusPartialContent}[rg]; resp.StatusCode != want {
			t.Errorf("range %q: %s", rg, resp.Status)
		}
		if rg != "" && len(got) != 100 {
			t.Errorf("range %q: %d bytes", rg, len(got))
		}
		notAPage(t, "a film served as a page, range "+rg, resp, "application/octet-stream")
	}
}

// A stream that its source serves as a web page plays from a timeshift
// buffer as bytes.
func TestTimeshiftIsNeverAPage(t *testing.T) {
	h, u := shiftHarness(t, 1)
	u.mu.Lock()
	u.named = "text/html"
	u.mu.Unlock()
	u.bursts <- tsBurst(1, 9)
	link := h.shiftLink(7, "tv/1")
	resp := get(t, link)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %s", resp.Status)
	}
	if p := readPackets(t, resp.Body, 2); !isPAT(p) {
		t.Errorf("first packets %x", p[:8])
	}
	notAPage(t, "a stream from a timeshift buffer", resp, "application/octet-stream")
	resp.Body.Close()

	// The buffer keeps the headers of its tuner's answer. Whatever they
	// say, what plays from it is named as the hub names a source's answer.
	b := h.hub.lookup(h.nonceOf(link)).shift
	b.mu.Lock()
	b.ok.Set("Content-Type", "text/html")
	b.mu.Unlock()
	resp = get(t, link)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %s", resp.Status)
	}
	notAPage(t, "a buffer that kept a page's content type", resp, "application/octet-stream")
}

// The headers of a file's answer that a player gets never name a page.
func TestFileHeaders(t *testing.T) {
	to := http.Header{}
	passFileHeaders(to, http.Header{
		"Content-Type":   {"text/html"},
		"Content-Length": {"12"},
		"Content-Range":  {"bytes 0-11/40"},
		"Accept-Ranges":  {"bytes"},
		"Etag":           {`"a"`},
		"Set-Cookie":     {"provider=1"},
		"Refresh":        {"0; url=http://elsewhere.example/"},
	})
	if got := to.Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("the content type is %q", got)
	}
	if len(to) != 5 || to.Get("Content-Length") != "12" || to.Get("Content-Range") != "bytes 0-11/40" ||
		to.Get("Accept-Ranges") != "bytes" || to.Get("ETag") != `"a"` {
		t.Errorf("the headers passed on: %v", to)
	}
	to = http.Header{}
	passFileHeaders(to, http.Header{})
	if len(to) != 1 || to.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("the headers of an answer without any: %v", to)
	}
}
