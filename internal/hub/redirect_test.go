// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// A source whose address redirects a stream to another host sends that host
// no Referer, which would hold the address that the hub asked, with the
// login that it carries.
func TestARedirectedStreamLeavesNoRefererElsewhere(t *testing.T) {
	var mu sync.Mutex
	var referers []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		referers = append(referers, r.Header.Get("Referer"))
		mu.Unlock()
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write(tsBurst(1, 9))
	}))
	defer other.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/stream/1.ts", http.StatusFound)
	}))
	defer source.Close()
	h := newHarnessWith(t, 1, source.URL, []string{"/live/viewer/hunter2/1.ts"})
	resp := h.play(h.link(7, "live/viewer/hunter2/1.ts"))
	defer resp.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(referers) == 0 {
		t.Fatal("the redirect was not followed")
	}
	for _, r := range referers {
		if r != "" {
			t.Errorf("the other host got a Referer: %q", r)
		}
	}
}
