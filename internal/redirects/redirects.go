// SPDX-License-Identifier: AGPL-3.0-or-later

// Package redirects sets one rule for the redirects that a source's server
// sends, for every client that talks to a source (docs/security.md,
// *Secrets*). Go's client drops the headers Authorization and Cookie when
// a redirect leads to another domain and copies every other header, such as
// a Plex server's X-Plex-Token. It also sets Referer to the address that
// it came from, whole, with its path and query, which for an Xtream source
// holds the login. A source's server picks where a redirect leads, so none
// of that may go there.
package redirects

import (
	"errors"
	"net/http"
)

// MaxRedirects is how many redirects a request follows, as Go's client does.
const MaxRedirects = 10

// secret are the headers that carry a login or a token, and so go only
// where the request was sent first: to the same host, and never from https
// to http.
var secret = []string{"Authorization", "Proxy-Authorization", "Cookie", "Cookie2", "X-Plex-Token", "X-Emby-Token",
	"X-Mediabrowser-Token"}

// Rule is the CheckRedirect of a client that talks to a source. It follows
// at most MaxRedirects. It leaves out a Referer that the request did not
// set itself, which Go's client sets from the address it came from. And it
// leaves out the headers in secret when the redirect leads to another host
// than the request first went to, or when that request was made over https
// and the redirect is not.
func Rule(req *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return errors.New("stopped after 10 redirects")
	}
	first := via[0]
	if ref := first.Header.Get("Referer"); ref != "" {
		req.Header.Set("Referer", ref)
	} else {
		req.Header.Del("Referer")
	}
	// Go's client copies the first request's headers to every redirect, so
	// the check is made against the first request and not the last: a hop
	// from https to http, and another within http, must not bring the
	// secrets back.
	if req.URL.Host != first.URL.Host || (first.URL.Scheme == "https" && req.URL.Scheme != "https") {
		for _, k := range secret {
			req.Header.Del(k)
		}
	}
	return nil
}

// Client sets Rule on c, which talks to a source, and returns it. A client
// that has a rule of its own keeps it.
func Client(c *http.Client) *http.Client {
	if c.CheckRedirect == nil {
		c.CheckRedirect = Rule
	}
	return c
}
