// SPDX-License-Identifier: AGPL-3.0-or-later

package redirects

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// seen records the headers of the requests a server gets, by path.
type seen struct {
	mu   sync.Mutex
	hdrs map[string]http.Header
}

func (s *seen) record(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hdrs == nil {
		s.hdrs = map[string]http.Header{}
	}
	s.hdrs[r.URL.Path] = r.Header.Clone()
}

func (s *seen) get(path string) http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hdrs[path]
}

// A source that redirects to another host takes with it neither the login
// that the address holds, as a Referer, nor a token in a header of its own;
// within one host the token goes on, and a request's own Referer stays.
func TestARedirectKeepsTheLoginAtHome(t *testing.T) {
	var elsewhere, home seen
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.record(r)
	}))
	defer other.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		home.record(r)
		switch r.URL.Path {
		case "/live/viewer/hunter2/1.ts":
			http.Redirect(w, r, other.URL+"/stream/1.ts", http.StatusFound)
		case "/library/a":
			http.Redirect(w, r, "/library/b", http.StatusFound)
		}
	}))
	defer source.Close()
	client := Client(&http.Client{})

	do := func(path string, set map[string]string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, source.URL+path, nil)
		for k, v := range set {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}

	// To another host: no Referer, and none of the headers that carry a login.
	do("/live/viewer/hunter2/1.ts", map[string]string{"X-Plex-Token": "token", "Authorization": "Bearer token", "Cookie": "mac=00:1A:79:00:00:01",
		"X-Emby-Token": "token"})
	got := elsewhere.get("/stream/1.ts")
	if got == nil {
		t.Fatal("the redirect was not followed")
	}
	for _, k := range []string{"Referer", "X-Plex-Token", "Authorization", "Cookie", "X-Emby-Token"} {
		if v := got.Get(k); v != "" {
			t.Errorf("the other host got %s: %q", k, v)
		}
	}

	// A request's own Referer is kept, to the other host too, as the
	// Stalker adapter sets it on purpose.
	do("/live/viewer/hunter2/1.ts", map[string]string{"Referer": "http://portal.example/c/"})
	if got := elsewhere.get("/stream/1.ts").Get("Referer"); got != "http://portal.example/c/" {
		t.Errorf("the request's own Referer became %q", got)
	}

	// Within one host, the token goes on and no Referer is made up.
	do("/library/a", map[string]string{"X-Plex-Token": "token"})
	if got := home.get("/library/b"); got.Get("X-Plex-Token") != "token" || got.Get("Referer") != "" {
		t.Errorf("within the host: token %q, Referer %q", got.Get("X-Plex-Token"), got.Get("Referer"))
	}
}

func TestRuleStopsAtTenRedirects(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer srv.Close()
	_, err := Client(&http.Client{}).Get(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "10 redirects") {
		t.Fatalf("error %v", err)
	}
	if n != 10 {
		t.Errorf("the server was asked %d times, want 10", n)
	}
}

// A redirect from https to http takes no token to the plain address, even
// within a host.
func TestRuleDropsSecretsOnADowngrade(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://source.example/a", nil)
	next, _ := http.NewRequest(http.MethodGet, "http://source.example/a", nil)
	next.Header.Set("X-Plex-Token", "token")
	next.Header.Set("Authorization", "Bearer token")
	if err := Rule(next, []*http.Request{first}); err != nil {
		t.Fatal(err)
	}
	if next.Header.Get("X-Plex-Token") != "" || next.Header.Get("Authorization") != "" {
		t.Errorf("headers after a downgrade: %v", next.Header)
	}
	same, _ := http.NewRequest(http.MethodGet, "https://source.example/b", nil)
	same.Header.Set("X-Plex-Token", "token")
	if err := Rule(same, []*http.Request{first}); err != nil || same.Header.Get("X-Plex-Token") != "token" {
		t.Errorf("within https: %v, %v", same.Header, err)
	}
}

// Go's client copies the first request's headers to every redirect, so a
// token that a hop to http left out comes back on the next hop. After
// https, then http, then http again, none may go to the plain address.
func TestRuleKeepsSecretsOffPlainHTTPAfterTwoHops(t *testing.T) {
	var mu sync.Mutex
	got := map[string]http.Header{}
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		got[r.URL.String()] = r.Header.Clone()
		mu.Unlock()
		res := &http.Response{StatusCode: http.StatusFound, Header: http.Header{}, Body: http.NoBody, Request: r}
		switch r.URL.Path {
		case "/a":
			res.Header.Set("Location", "http://source.example/b")
		case "/b":
			res.Header.Set("Location", "http://source.example/c")
		default:
			res.StatusCode = http.StatusOK
		}
		return res, nil
	})
	c := Client(&http.Client{Transport: rt})
	req, _ := http.NewRequest(http.MethodGet, "https://source.example/a", nil)
	req.Header.Set("X-Plex-Token", "token")
	req.Header.Set("Authorization", "Bearer token")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if got["https://source.example/a"].Get("X-Plex-Token") != "token" {
		t.Fatalf("the first request lost its token: %v", got["https://source.example/a"])
	}
	for _, u := range []string{"http://source.example/b", "http://source.example/c"} {
		h, ok := got[u]
		if !ok {
			t.Fatalf("%s was not asked for", u)
		}
		if h.Get("X-Plex-Token") != "" || h.Get("Authorization") != "" {
			t.Errorf("%s was sent %v", u, h)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientKeepsARuleOfItsOwn(t *testing.T) {
	own := errors.New("its own")
	c := Client(&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return own }})
	if err := c.CheckRedirect(&http.Request{URL: &url.URL{}}, nil); err != own {
		t.Errorf("the client's own rule was replaced: %v", err)
	}
}

// Every client that this program makes for a source has the rule: no
// http.Client is made without redirects.Client or a CheckRedirect of its
// own, and none is the default client, so that a client made later cannot
// forget it.
func TestEveryClientHasTheRule(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	found := 0
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				return err
			}
			// The parents of the nodes, to see what a client is passed to.
			var stack []ast.Node
			ast.Inspect(f, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				stack = append(stack, n)
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if id, ok := n.X.(*ast.Ident); ok && id.Name == "http" && n.Sel.Name == "DefaultClient" {
						t.Errorf("%s uses http.DefaultClient, which has no rule for redirects", fset.Position(n.Pos()))
					}
				case *ast.CompositeLit:
					sel, ok := n.Type.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Client" {
						break
					}
					if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "http" {
						break
					}
					found++
					if hasKey(n, "CheckRedirect") || passedToRule(stack) {
						break
					}
					t.Errorf("%s makes an http.Client without redirects.Client", fset.Position(n.Pos()))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if found < 8 {
		t.Errorf("found %d clients, which is fewer than the program makes: the walk looks in the wrong place", found)
	}
}

func hasKey(lit *ast.CompositeLit, key string) bool {
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return true
			}
		}
	}
	return false
}

// passedToRule reports whether the literal at the top of stack is, as &T{},
// the argument of a call to redirects.Client.
func passedToRule(stack []ast.Node) bool {
	if len(stack) < 3 {
		return false
	}
	if u, ok := stack[len(stack)-2].(*ast.UnaryExpr); !ok || u.Op != token.AND {
		return false
	}
	call, ok := stack[len(stack)-3].(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Client" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "redirects"
}
