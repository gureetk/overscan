// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// A file sent with a form is kept by Go's HTTP server in a temporary file
// while the form is read, when it is larger than what a form keeps in
// memory. The server removes those files once the request is done, through
// every wrapper of the request on the way: an upload of a playlist, here,
// leaves nothing behind in the temporary directory.
func TestUploadsLeaveNoTemporaryFiles(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	h := newRouteHarness(t)
	front := httptest.NewServer(h.srv.Handler())
	defer front.Close()

	line := "#EXTINF:-1,One\nhttp://192.0.2.1/live/one.ts\n"
	playlist := "#EXTM3U\n" + strings.Repeat(line, (512<<10)/len(line))
	// Tested first, then added.
	for _, test := range []string{"1", ""} {
		target := "/admin/sources"
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range map[string]string{"csrf": h.csrf, "name": "uploaded", "type": "m3u", "max_connections": "1",
			"refresh": "21600", "numbers": "playlist", "test": test} {
			_ = mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("playlist_file", "big.m3u")
		_, _ = fw.Write([]byte(playlist))
		_ = mw.Close()
		r, _ := http.NewRequest(http.MethodPost, front.URL+target, &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.AddCookie(h.cookie)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			t.Fatalf("%s: %s", target, resp.Status)
		}
		// The answer can reach the client a moment before its handler
		// returns, and the files go after that.
		var left []string
		for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			entries, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatal(err)
			}
			left = left[:0]
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), "multipart-") {
					left = append(left, e.Name())
				}
			}
			if len(left) == 0 || time.Now().After(deadline) {
				break
			}
		}
		if len(left) > 0 {
			t.Errorf("%s (test %q) left %v in the temporary directory", target, test, left)
		}
	}
}
