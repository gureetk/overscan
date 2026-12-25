// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"overscan.gureet.ca/internal/netguard"
)

// What the fetches find of the pictures' servers (D180). A server that is
// busy or cannot be reached is left alone for a while once a few of its
// pictures in a row could not be fetched: each would otherwise hold one of
// the few fetches that run at once until it timed out, and the pictures of
// the servers that work would wait behind them. And a server whose name is
// not found, or whose certificate is not trusted, is gone for good only if
// another one answers now: without the internet, or behind a network's
// sign-in page, every server looks gone.

const (
	// maxMisses is how many fetches in a row fail for want of an answer
	// before a server is left alone.
	maxMisses = 4
	// serverPause is how long a server is left alone. One fetch is then
	// tried, and the others go on only if it finds an answer.
	serverPause = time.Minute
	// answersFor is how long an answer shows that the network works. After
	// that, the server is asked again.
	answersFor = 10 * time.Minute
	// askTimeout is how long a server that is asked again has to answer.
	askTimeout = 10 * time.Second
)

var (
	// ErrNoServer is the error for an address whose server is gone: its
	// name is not found, or its certificate is not trusted, while another
	// picture's server answers.
	ErrNoServer = errors.New("artwork: the image's server is gone")

	errNoName      = errors.New("the name of the image's server was not found")
	errCertificate = errors.New("the certificate of the image's server is not trusted")
	errTimeout     = errors.New("the image's server did not answer in time")
	errUnreached   = errors.New("the image's server could not be reached")
	// errPaused is the error for a picture that was not asked for, since
	// its server is left alone.
	errPaused = errors.New("the image's server is left alone for a while")
)

// servers is what the last fetches found of the pictures' servers.
type servers struct {
	mu sync.Mutex
	// answered are the last two servers on the internet that answered,
	// the last one first.
	answered [2]answered
	// missed holds the servers whose last fetches failed for want of an
	// answer, by their host.
	missed map[string]missed
}

type answered struct {
	root       url.URL // the server's address, without a path
	publicOnly bool    // it may be reached at public addresses only (D121)
	at         time.Time
}

type missed struct {
	n  int // in a row
	at time.Time
}

// paused reports whether a server is left alone now. If its time is up, it
// is not, for the one fetch that asks first.
func (s *servers) paused(host string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.missed[host]
	if !ok || m.n < maxMisses {
		return false
	}
	if now.Sub(m.at) < serverPause {
		return true
	}
	s.missed[host] = missed{m.n, now}
	return false
}

// miss records a fetch that failed for want of an answer.
func (s *servers) miss(host string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.missed == nil {
		s.missed = map[string]missed{}
	}
	s.missed[host] = missed{min(s.missed[host].n+1, maxMisses), now}
}

// answer records that a server answered, and, if it is on the internet,
// that the network works.
func (s *servers) answer(u *url.URL, publicOnly, internet bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.missed, u.Host)
	if !internet {
		return
	}
	if s.answered[0].root.Hostname() != u.Hostname() {
		s.answered[1] = s.answered[0]
	}
	s.answered[0] = answered{url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/"}, publicOnly, now}
}

// other returns the last server on the internet that answered, other than
// the one with a name.
func (s *servers) other(name string) (answered, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.answered {
		if !a.at.IsZero() && a.root.Hostname() != name {
			return a, true
		}
	}
	return answered{}, false
}

// forget forgets the servers that were last missed before a time.
func (s *servers) forget(before time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for host, m := range s.missed {
		if m.at.Before(before) {
			delete(s.missed, host)
		}
	}
}

// remote returns a request like r that notes in addr the address of each
// connection it is sent on: once it is answered, the one that answered.
func remote(r *http.Request, addr *netip.Addr) *http.Request {
	return r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			*addr = netip.Addr{}
			if a, err := netip.ParseAddrPort(info.Conn.RemoteAddr().String()); err == nil {
				*addr = a.Addr().Unmap()
			}
		},
	}))
}

// judge records what a fetch from u found of its server, and returns the
// fetch's error, ErrNoServer if the server is gone. addr is the address
// that answered, if one did.
func (c *Cache) judge(u *url.URL, publicOnly bool, addr netip.Addr, err error) error {
	switch {
	case errors.Is(err, netguard.ErrNotPublic):
		return err // no server was asked
	case err == nil || Settled(err):
		c.servers.answer(u, publicOnly, addr.IsValid() && c.public(addr), c.now())
		return err
	case (errors.Is(err, errNoName) || errors.Is(err, errCertificate)) && c.anotherAnswers(u.Hostname()):
		return ErrNoServer
	}
	c.servers.miss(u.Host, c.now())
	return err
}

// anotherAnswers reports whether a picture's server on the internet, other
// than the one with a name, answers now. It asks one that has answered
// before, unless that was just now.
func (c *Cache) anotherAnswers(name string) bool {
	a, ok := c.servers.other(name)
	if !ok {
		return false
	}
	if c.now().Sub(a.at) < answersFor {
		return true
	}
	req, err := http.NewRequest(http.MethodHead, a.root.String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", c.userAgent)
	client := *netguard.Client(c.client, a.publicOnly)
	client.Timeout = askTimeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var addr netip.Addr
	resp, err := client.Do(remote(req, &addr))
	if err != nil {
		return false
	}
	resp.Body.Close()
	if !addr.IsValid() || !c.public(addr) {
		return false
	}
	c.servers.answer(&a.root, a.publicOnly, true, c.now())
	return true
}

// unanswered returns the error for a fetch that got no answer, in words
// that name neither the server nor its address.
func unanswered(err error) error {
	var name *net.DNSError
	var certificate *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.Is(err, netguard.ErrNotPublic):
		return netguard.ErrNotPublic
	case errors.As(err, &name) && name.IsNotFound:
		return errNoName
	case errors.As(err, &certificate):
		return errCertificate
	case errors.As(err, &timeout) && timeout.Timeout():
		return errTimeout
	}
	return errUnreached
}
