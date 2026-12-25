// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"context"
	"crypto/tls"
	"errors"
	"image/color"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"overscan.gureet.ca/internal/netguard"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// internet is a made-up internet: a picture's server, and hosts whose
// names a cache finds, or not.
type internet struct {
	srv     *httptest.Server
	picture []byte

	mu    sync.Mutex
	hits  map[string]int   // requests, by method, host and path
	dials map[string]int   // by host
	fails map[string]error // why a host cannot be reached
}

// newInternet returns a made-up internet, and a cache whose fetches reach
// it alone. Every host that does not fail leads to the one server, which
// has a picture at each path but those named after a status.
func newInternet(t *testing.T) (*internet, *Cache) {
	t.Helper()
	n := &internet{hits: map[string]int{}, dials: map[string]int{}, fails: map[string]error{}}
	n.picture = encodePNG(t, solid(40, 60, color.NRGBA{40, 120, 200, 255}))
	n.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		n.hits[r.Method+" "+r.Host+r.URL.Path]++
		n.mu.Unlock()
		status, page := map[string]int{"/204.png": 204, "/401.png": 401, "/403.png": 403, "/404.png": 404, "/410.png": 410, "/414.png": 414,
			"/408.png": 408, "/425.png": 425, "/429.png": 429, "/500.png": 500, "/503.png": 503}[r.URL.Path]
		switch {
		case page:
			w.WriteHeader(status)
		case strings.HasPrefix(r.URL.Path, "/page"):
			io.WriteString(w, "<html>not an image</html>")
		default:
			w.Write(n.picture)
		}
	}))
	t.Cleanup(n.srv.Close)
	c := New(t.TempDir(), quiet(), "test")
	c.public = func(netip.Addr) bool { return true }
	c.client.Transport = &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(address)
			n.mu.Lock()
			n.dials[host]++
			err := n.fails[host]
			n.mu.Unlock()
			if err != nil {
				return nil, &net.OpError{Op: "dial", Net: network, Err: err}
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", n.srv.Listener.Addr().String())
		},
	}
	return n, c
}

func (n *internet) fail(err error, hosts ...string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, h := range hosts {
		n.fails[h] = err
	}
}

func (n *internet) dialled(host string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dials[host]
}

func (n *internet) asked(what string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.hits[what]
}

func noName(host string) error {
	return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// TestLoad checks what a lookup of posters learns of one (D183): that it
// loads, that it does not, or that its server could not say now.
func TestLoad(t *testing.T) {
	n, c := newInternet(t)
	for _, tc := range []struct {
		address        string
		loads, settled bool
	}{
		{"http://pictures.example/good.png", true, true},
		{"http://pictures.example/404.png", false, true},
		{"http://pictures.example/page.html", false, true},
		{"http://pictures.example/503.png", false, false},
	} {
		if loads, settled := c.Load(context.Background(), tc.address, "", false); loads != tc.loads || settled != tc.settled {
			t.Errorf("%s: loads %v, settled %v; want %v, %v", tc.address, loads, settled, tc.loads, tc.settled)
		}
	}
	// What it fetched is there for the first device that asks.
	for _, kind := range []Kind{PosterKind, LargePosterKind} {
		if _, _, err := c.Get(context.Background(), kind, "http://pictures.example/good.png", ""); err != nil {
			t.Error(err)
		}
	}
	if got := n.asked("GET pictures.example/good.png"); got != 1 {
		t.Errorf("fetched the poster %d times, want once", got)
	}
}

// Each reason why a picture cannot be had is answered with the status that
// says whether to ask again (D180), and in words that do not name its
// server.
func TestAnswer(t *testing.T) {
	n, c := newInternet(t)
	n.fail(noName("gone.example"), "gone.example")
	n.fail(&tls.CertificateVerificationError{Err: errors.New("certificate is valid for other.example, not expired.example")}, "expired.example")
	n.fail(&net.DNSError{Err: "server misbehaving", Name: "nodns.example", IsTemporary: true}, "nodns.example")
	n.fail(syscall.ECONNREFUSED, "refused.example")
	n.fail(context.DeadlineExceeded, "slow.example")
	n.fail(&netguard.NotPublicError{Addr: netip.MustParseAddr("192.168.0.9")}, "home.example")
	get := func(address string) error {
		_, _, err := c.Get(context.Background(), PosterKind, address, "")
		return err
	}
	if err := get("http://pictures.example/good.png"); err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]int{
		"http://pictures.example/404.png":   http.StatusNotFound,
		"http://pictures.example/410.png":   http.StatusNotFound,
		"http://pictures.example/414.png":   http.StatusNotFound,
		"http://pictures.example/204.png":   http.StatusForbidden,
		"http://pictures.example/401.png":   http.StatusForbidden,
		"http://pictures.example/403.png":   http.StatusForbidden,
		"http://pictures.example/page.html": http.StatusForbidden,
		"ftp://pictures.example/a.png":      http.StatusForbidden,
		"http://gone.example/a.png":         http.StatusForbidden,
		"https://expired.example/a.png":     http.StatusForbidden,
		"http://home.example/a.png":         http.StatusForbidden,
		"http://busy.example/408.png":       http.StatusServiceUnavailable,
		"http://busy.example/425.png":       http.StatusServiceUnavailable,
		"http://busy2.example/429.png":      http.StatusServiceUnavailable,
		"http://busy2.example/500.png":      http.StatusServiceUnavailable,
		"http://busy2.example/503.png":      http.StatusServiceUnavailable,
		"http://nodns.example/a.png":        http.StatusServiceUnavailable,
		"http://refused.example/a.png":      http.StatusServiceUnavailable,
		"http://slow.example/a.png":         http.StatusServiceUnavailable,
	} {
		err := get(address)
		if err == nil {
			t.Errorf("%s: a picture", address)
			continue
		}
		if got := answer(err); got != want {
			t.Errorf("%s: %d for %v, want %d", address, got, err, want)
		}
		if strings.Contains(err.Error(), ".example") || strings.Contains(err.Error(), "192.168") {
			t.Errorf("%s: %q names the server", address, err)
		}
	}
}

// A picture is fetched again two minutes after its server was busy, and an
// hour after its address gave none.
func TestFetchedAgain(t *testing.T) {
	n, c := newInternet(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	for _, step := range []struct {
		after         time.Duration
		busy, missing int
	}{{0, 1, 1}, {retrySoon - time.Second, 1, 1}, {time.Second, 2, 1}, {retryAfter - retrySoon, 3, 2}} {
		now = now.Add(step.after)
		c.Logo(context.Background(), "http://busy.example/503.png", "")
		c.Logo(context.Background(), "http://pictures.example/404.png", "")
		if busy, missing := n.asked("GET busy.example/503.png"), n.asked("GET pictures.example/404.png"); busy != step.busy || missing != step.missing {
			t.Errorf("%v later: asked %d and %d times, want %d and %d", step.after, busy, missing, step.busy, step.missing)
		}
	}
}

// A server that did not answer for a few pictures in a row is left alone
// for a minute, and then until one of them can be fetched. Its other
// pictures are not counted as failed meanwhile.
func TestServerLeftAlone(t *testing.T) {
	n, c := newInternet(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	get := func(address string) error {
		_, _, err := c.Get(context.Background(), PosterKind, address, "")
		return err
	}
	n.fail(syscall.ECONNREFUSED, "down.example")
	for _, p := range []string{"1", "2", "3", "4"} {
		if err := get("http://down.example/" + p + ".png"); !errors.Is(err, errUnreached) {
			t.Fatalf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"5", "6"} {
		if err := get("http://down.example/" + p + ".png"); !errors.Is(err, errPaused) || answer(err) != http.StatusServiceUnavailable {
			t.Errorf("%s: %v, want it left alone", p, err)
		}
	}
	if err := get("http://pictures.example/good.png"); err != nil {
		t.Errorf("another server's picture: %v", err)
	}
	if got := n.dialled("down.example"); got != maxMisses {
		t.Errorf("tried %d times, want %d", got, maxMisses)
	}

	// A minute later one is tried, and the others wait for what it finds.
	now = now.Add(serverPause)
	if err := get("http://down.example/5.png"); !errors.Is(err, errUnreached) {
		t.Errorf("a minute later: %v", err)
	}
	if err := get("http://down.example/6.png"); !errors.Is(err, errPaused) {
		t.Errorf("a minute later, another: %v", err)
	}
	now = now.Add(serverPause)
	n.fail(nil, "down.example")
	for _, p := range []string{"6", "7", "8"} {
		if err := get("http://down.example/" + p + ".png"); err != nil {
			t.Errorf("%s, once the server is back: %v", p, err)
		}
	}

	// Servers missed long ago are forgotten as the cache is tidied.
	n.fail(syscall.ECONNREFUSED, "down.example")
	get("http://down.example/9.png")
	now = now.Add(time.Hour)
	c.forgetFailures()
	if len(c.servers.missed) != 0 {
		t.Errorf("still kept: %v", c.servers.missed)
	}
}

// A server whose name is not found is gone only while another one answers
// (D180): without the internet, no name is found.
func TestServerGone(t *testing.T) {
	n, c := newInternet(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	get := func(address string) error {
		_, _, err := c.Get(context.Background(), PosterKind, address, "")
		return err
	}
	n.fail(noName("gone.example"), "gone.example")
	if err := get("http://gone.example/1.png"); !errors.Is(err, errNoName) {
		t.Errorf("before any server answered: %v", err)
	}
	// A server at home answers without the internet.
	c.public = func(netip.Addr) bool { return false }
	if err := get("http://media.example/1.png"); err != nil {
		t.Fatal(err)
	}
	if err := get("http://gone.example/2.png"); !errors.Is(err, errNoName) {
		t.Errorf("while only a server at home answers: %v", err)
	}
	c.public = func(netip.Addr) bool { return true }
	if err := get("http://pictures.example:8080/1.png"); err != nil {
		t.Fatal(err)
	}
	if err := get("http://gone.example/3.png"); !errors.Is(err, ErrNoServer) {
		t.Errorf("while another server answers: %v", err)
	}
	if got := n.asked("HEAD pictures.example:8080/"); got != 0 {
		t.Errorf("asked a server that answered just now again, %d times", got)
	}

	// Later, the server that answered last is asked whether it still does,
	// once.
	now = now.Add(answersFor)
	for _, p := range []string{"4", "5"} {
		if err := get("http://gone.example/" + p + ".png"); !errors.Is(err, ErrNoServer) {
			t.Errorf("%s, while another server still answers: %v", p, err)
		}
	}
	if got := n.asked("HEAD pictures.example:8080/"); got != 1 {
		t.Errorf("asked the other server %d times, want once", got)
	}

	// Without the internet, no server is gone.
	now = now.Add(answersFor)
	n.fail(noName("pictures.example"), "pictures.example")
	for _, address := range []string{"http://gone.example/6.png", "http://pictures.example:8080/2.png"} {
		if err := get(address); !errors.Is(err, errNoName) {
			t.Errorf("%s without the internet: %v", address, err)
		}
	}
}

// The poster of a server that is gone is recorded as failing, so that
// another takes its place, and one of a server that is busy is not; the
// answers say which may be asked for again soon.
func TestPosterOfAServerGone(t *testing.T) {
	n, c := newInternet(t)
	n.fail(noName("gone.example"), "gone.example")
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), quiet())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.UseKey(secrets.NewRandomBox())
	src, err := st.AddSource(ctx, source.Settings{Name: "main", Type: source.TypeXtream, URL: "http://provider.example:8080",
		Username: "viewer", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	posters := map[string]string{
		"Calm Alpha": "http://pictures.example/1.png",
		"Calm Bravo": "http://gone.example/1.png",
		"Calm Delta": "http://busy.example/503.png",
	}
	var films []store.LibraryTitle
	for name, poster := range posters {
		films = append(films, store.LibraryTitle{Key: name, Name: name, Poster: poster})
	}
	if _, err := st.ApplyLibrary(ctx, src, store.KindMovie, nil, films, time.Now()); err != nil {
		t.Fatal(err)
	}
	rows, err := st.SearchTitles(ctx, "calm", 10, store.EverySource)
	if err != nil || len(rows) != 3 {
		t.Fatalf("films %+v, %v", rows, err)
	}
	srv := httptest.NewServer(Handler(st, c, quiet()))
	t.Cleanup(srv.Close)
	for _, r := range rows {
		want, again := http.StatusOK, ""
		switch r.Name {
		case "Calm Bravo":
			want = http.StatusForbidden
		case "Calm Delta":
			want, again = http.StatusServiceUnavailable, "120"
		}
		if r.Name != "Calm Alpha" {
			// Another server has answered by now, whichever came first.
			if _, _, err := c.Get(ctx, PosterKind, posters["Calm Alpha"], ""); err != nil {
				t.Fatal(err)
			}
		}
		resp, err := http.Get(srv.URL + TitlePath(PosterKind, r.ID, r.Poster))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want || resp.Header.Get("Retry-After") != again {
			t.Errorf("%s: %d, Retry-After %q", r.Name, resp.StatusCode, resp.Header.Get("Retry-After"))
		}
	}
	if _, failing, err := st.PictureCounts(ctx); failing != 1 || err != nil {
		t.Errorf("recorded %d, %v; want the one whose server is gone", failing, err)
	}
}

// A server whose certificate is not trusted is told from one that cannot
// be reached, as Go's own client reports it.
func TestUntrustedCertificate(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the client's refusal
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c := New(t.TempDir(), quiet(), "test")
	if _, _, err := c.Logo(context.Background(), srv.URL+"/logo.png", ""); !errors.Is(err, errCertificate) {
		t.Errorf("an untrusted certificate: %v", err)
	}
}
