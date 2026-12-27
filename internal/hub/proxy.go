// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"overscan.gureet.ca/internal/hls"
	"overscan.gureet.ca/internal/netguard"
)

const (
	// maxPlaylistBytes caps an HLS playlist.
	maxPlaylistBytes = 2 << 20

	// maxResources caps how many HLS resources a session remembers; a live
	// playlist only ever lists the last few segments.
	maxResources = 1024

	// maxPlaylistAddresses caps the addresses of a playlist that is passed
	// on to a player: writePlaylist makes a resource of each under the
	// hub's lock, and a session remembers only the last maxResources.
	maxPlaylistAddresses = 16384

	copyBufferBytes = 64 << 10
)

// resource is an address in an HLS playlist of a session that its player
// asks the hub for: a segment, a key or another playlist.
type resource struct {
	target string // the upstream address
	// ranged says that the playlist lists parts of it by their bytes, as
	// where many segments are one file. Its player then asks for such a
	// part, and gets it if partsOf says so.
	ranged bool
	parts  parts
}

// parts says whether the parts of a file go to a player as they are.
type parts int

const (
	partsUnknown parts = iota // the hub has not looked at the file yet
	partsPass
	partsNever // the player gets all of it, whatever it asks for
)

// onePart matches a request for one part of a file by its bytes.
var onePart = regexp.MustCompile(`^bytes=([0-9]+-[0-9]*|-[0-9]+)$`)

// proxy plays a resource of s to a request of its player's. It counts the
// request as one of s's, which takes s's place again if s had stopped, or
// is refused.
func (h *Hub) proxy(w http.ResponseWriter, r *http.Request, s *session, res resource) {
	if err := h.begin(s); err != nil {
		h.noPlace(w, s, err)
		return
	}
	defer h.finish(s)
	defer freeAtEnd(s, w)()
	part := ""
	if v := r.Header.Get("Range"); res.ranged && onePart.MatchString(v) && h.partsOf(r.Context(), s, res) == partsPass {
		part = v
	}
	h.copyIn(r.Context(), w, s, res.target, part, false)
}

// partsOf says whether the parts of a file that a playlist lists go to the
// player as they are. Those of a playlist do not: the hub rewrites its
// addresses, for which it takes all of it. A part does not show what its file
// is, so the hub asks for the file's first bytes, once in a session.
func (h *Hub) partsOf(ctx context.Context, s *session, res resource) parts {
	if res.parts != partsUnknown {
		return res.parts
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	resp, err := h.getPart(ctx, s, res.target, "bytes=0-1023")
	if err != nil {
		return partsUnknown // the request for the file itself says what is wrong
	}
	defer resp.Body.Close()
	found := partsNever
	if resp.StatusCode == http.StatusPartialContent && !encoded(resp) && !isPlaylist(resp, bufio.NewReader(resp.Body)) {
		found = partsPass
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if n, ok := s.indexes[res.target]; ok {
		now := s.resources[n]
		now.parts = found
		s.resources[n] = now
	}
	return found
}

// encoded reports whether an answer with a part of a file holds something
// other than the file's own bytes, such as a part of it compressed. The hub
// cannot tell what that is.
func encoded(resp *http.Response) bool {
	e := resp.Header.Get("Content-Encoding")
	return e != "" && !strings.EqualFold(e, "identity")
}

// copyIn plays target, an upstream address, or the part of it that part, a
// Range header, asks for unless it is "", to w as part of s, for as long as
// parent lasts. continuous says that the device asked for a continuous
// stream: if the source answers with an HLS playlist, the relay plays it as
// one (D42). Otherwise an HLS playlist is rewritten so that every address in
// it goes through the hub, and anything else is copied as it arrives. A
// continuous stream goes through the repeat filter (D43), and then through
// ffmpeg if its channel is set to be repaired (D57). A continuous link made
// for an HLS address so that it can be repaired (D61) is refused if the
// relay cannot play the stream.
//
// It does not count the request as a player's: a timeshift buffer's tuner
// uses it (D92), with the buffer as w, and so does a request that is counted
// already, such as a turn of a past programme's session (D81). A timeshift
// buffer, like a past programme, gets no HLS playlist: its stream is
// relayed, or refused.
func (h *Hub) copyIn(parent context.Context, w http.ResponseWriter, s *session, target, part string, continuous bool) {
	// The request ends when the device goes away or the session ends.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()

	resp, err := h.getPart(ctx, s, target, part)
	if err == nil && resp.StatusCode == http.StatusPartialContent && encoded(resp) {
		resp.Body.Close()
		resp, err = h.get(ctx, s, target)
	}
	var refused *statusError
	if part != "" && errors.As(err, &refused) && refused.code == http.StatusRequestedRangeNotSatisfiable {
		// The player asked for more than there is. Nothing is wrong with
		// the channel, so it does not count as failing.
		h.log.Info("a player asked for a part that a stream's file does not have", s.what(), s.channel,
			"source", h.source(s.sourceID).Name)
		if refused.size != "" {
			w.Header().Set("Content-Range", refused.size)
		}
		http.Error(w, "the file has no such part", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			h.getFailed(w, s, err)
		}
		return
	}
	h.serve(ctx, w, s, target, continuous, resp)
}

// getFailed logs why a stream's source did not answer with it, and tells w
// so, unless w is nil. A live channel's stream is remembered as failing
// (D109).
func (h *Hub) getFailed(w http.ResponseWriter, s *session, err error) {
	if errors.Is(err, errEnded) {
		return // its session has ended: no one is there to tell, and the source did nothing
	}
	src := h.source(s.sourceID).Name
	if s.kind == kindEntry {
		h.markFailing(s.channelID)
		h.noteFailed(s)
	}
	var refused *statusError
	if errors.As(err, &refused) {
		s.refusal.Store(int32(refused.code))
		h.log.Warn("a stream's source refused it", s.what(), s.channel, "source", src, "status", refused.status)
		if w != nil {
			http.Error(w, "the source answered "+refused.status, http.StatusBadGateway)
		}
		return
	}
	s.refusal.Store(0)
	h.log.Warn("cannot reach a stream", s.what(), s.channel, "source", src, "error", err)
	if w != nil {
		http.Error(w, "the source cannot be reached", http.StatusBadGateway)
	}
}

// serve plays what a stream's source answered with, resp, to w.
func (h *Hub) serve(ctx context.Context, w http.ResponseWriter, s *session, target string, continuous bool, resp *http.Response) {
	src := h.source(s.sourceID).Name
	// A live stream whose source goes silent, with its connection open,
	// ends after liveSilence, so that whoever reads it asks again: a
	// buffer's tuner, a recording or a player. A past programme, which
	// would start again from its beginning, is left as it was.
	var silent *silentBody
	if continuous && s.aired.IsZero() {
		silent = newSilentBody(resp.Body, liveSilence)
		resp.Body = silent
	}
	defer resp.Body.Close()

	body := bufio.NewReaderSize(resp.Body, copyBufferBytes)
	if isPlaylist(resp, body) {
		data, err := readPlaylist(body)
		resp.Body.Close()
		switch {
		case errors.Is(err, errPlaylistTooLarge):
			h.log.Warn("an HLS playlist is too large", s.what(), s.channel, "source", src)
			http.Error(w, "the playlist is too large", http.StatusBadGateway)
			return
		case err != nil:
			http.Error(w, "the source broke off", http.StatusBadGateway)
			return
		}
		addresses := playlistAddresses(data)
		if continuous {
			relayed, unsupported := h.relayHLS(ctx, w, s, target, resp.Request.URL, data)
			switch {
			case relayed:
				return
			case s.kind == kindArchive:
				h.log.Warn("cannot relay a past programme's HLS stream", "channel", s.channel, "programme", s.programme,
					"source", src, "reason", "it has "+unsupported)
				http.Error(w, "this programme's stream cannot be relayed", http.StatusBadGateway)
				return
			case s.shift != nil:
				h.log.Warn("cannot relay an HLS stream into a timeshift buffer", "channel", s.channel,
					"source", src, "reason", "it has "+unsupported)
				http.Error(w, "this stream cannot be relayed", http.StatusBadGateway)
				return
			case h.relayingToRepair(s):
				// The link is continuous only so that the stream can be
				// repaired, and the player it went to may not play a
				// playlist: refuse, so that the player asks again, and
				// gets an HLS link.
				h.cannotRelay(s, unsupported)
				http.Error(w, "this HLS stream cannot be made one stream to repair it; ask for the channel again", http.StatusBadGateway)
				return
			}
			if addresses <= maxPlaylistAddresses {
				h.log.Warn("cannot relay an HLS stream; the player gets its playlist",
					s.what(), s.channel, "source", src, "reason", "it has "+unsupported)
			} else {
				h.log.Warn("cannot relay an HLS stream, and its playlist lists too many addresses to pass on",
					s.what(), s.channel, "source", src, "reason", "it has "+unsupported, "addresses", addresses)
				http.Error(w, "the playlist lists too many addresses", http.StatusBadGateway)
				return
			}
		}
		if addresses > maxPlaylistAddresses {
			h.log.Warn("an HLS playlist lists too many addresses", s.what(), s.channel, "source", src, "addresses", addresses)
			http.Error(w, "the playlist lists too many addresses", http.StatusBadGateway)
			return
		}
		h.writePlaylist(w, s, resp.Request.URL, data)
		return
	}

	w.Header().Set("Content-Type", contentType(resp.Header.Get("Content-Type")))
	// What a continuous stream comes to is not what its source sends: a
	// transcode or a repair makes a stream of its own, and the repeat
	// filter leaves packets out. A player given the source's length would
	// wait for bytes that never come, or lose those past it.
	if cl := resp.Header.Get("Content-Length"); cl != "" && !continuous {
		w.Header().Set("Content-Length", cl)
	}
	status := http.StatusOK
	if resp.StatusCode == http.StatusPartialContent {
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", resp.Header.Get("Content-Range"))
	}
	w.WriteHeader(status)
	if continuous {
		s.newStream()
	}
	dst := h.sink(ctx, w, s, continuous)
	defer dst.close()
	var out io.Writer = dst
	var filter *repeatFilter
	if continuous {
		filter = h.repeatFilter(dst, s)
		out = filter
	}
	buf := make([]byte, copyBufferBytes)
	started := h.now()
	var sent int64
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				if _, direct := dst.(directSink); direct {
					h.bufferWriteFailed(ctx, w, s, werr)
				}
				return
			}
			dst.flush()
			s.bytes.Add(int64(n))
			h.passed(s, buf[:n])
			sent += int64(n)
		}
		if rerr != nil {
			if filter == nil || filter.Close() == nil {
				dst.finish()
			}
			// A live stream should not end while its player is there: say
			// so, since the player then stalls or starts it again.
			if continuous && ctx.Err() == nil {
				after := h.now().Sub(started).Round(100 * time.Millisecond)
				if rerr == io.EOF {
					h.log.Info("the source ended a stream", s.what(), s.channel, "source", src, "after", after, "bytes", sent)
				} else if silent != nil && silent.fired.Load() {
					h.log.Warn("a stream's source sent nothing for a while, so the hub ended the request",
						s.what(), s.channel, "source", src, "after", after, "bytes", sent, "silence", liveSilence)
				} else {
					h.log.Warn("a stream's source broke off", s.what(), s.channel, "source", src, "after", after, "bytes", sent, "error", fetchError(rerr))
				}
			}
			return
		}
	}
}

// bufferWriteFailed says in the log, once until a write goes through again,
// that a stream's copy into a buffer failed, as when the disk is full beyond
// what the buffer can free by dropping its own oldest file: the tuner then
// asks its source again, and the log would say nothing of why. A failed write
// to a player is not said: the player went away. Nor is one through ffmpeg,
// whose own end is the likelier cause.
func (h *Hub) bufferWriteFailed(ctx context.Context, w http.ResponseWriter, s *session, err error) {
	b, ok := w.(*shift)
	if !ok || ctx.Err() != nil || errors.Is(err, errShiftClosed) || !b.writeFailed.CompareAndSwap(false, true) {
		return
	}
	h.log.Warn("a channel's buffer cannot be written, so its stream stops and the source is asked for it again",
		"channel", s.channel, "source", h.source(s.sourceID).Name, "error", err)
}

// statusError is an upstream answer that is not the one asked for, such as
// one other than 200 OK.
type statusError struct {
	code   int
	status string // such as "404 Not Found"
	size   string // the Content-Range of a 416, such as "bytes */1234"
}

func (e *statusError) Error() string { return "the source answered " + e.status }

// countUpstream counts a request to the source that s is about to make, and
// reports false, counting nothing, if s has ended: nothing is asked for it.
func (h *Hub) countUpstream(s *session) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.ended {
		return false
	}
	s.upstream.Add(1)
	return true
}

// get requests target from upstream for s, with the source's user agent.
// An answer other than 200 OK is a *statusError, and a session that has
// ended is errEnded. Errors never quote the address, which can hold
// credentials.
//
// It first waits for the answers of the source's ended streams to close,
// so that the source never sees more streams than its limit, and counts
// the answer as open for s until it is closed.
func (h *Hub) get(ctx context.Context, s *session, target string) (*http.Response, error) {
	return h.getPart(ctx, s, target, "")
}

// getPart is get for a part of target, which part names as a Range header
// does, or for all of it if part is "". A source that knows no parts answers
// 200 OK with all of it.
func (h *Hub) getPart(ctx context.Context, s *session, target, part string) (*http.Response, error) {
	h.waitClosed(ctx, s)
	var conn net.Conn
	req, err := http.NewRequestWithContext(traceConn(ctx, &conn), http.MethodGet, target, nil)
	if err != nil {
		return nil, fetchError(err)
	}
	ua := h.source(s.sourceID).UserAgent
	if ua == "" {
		ua = h.userAgent
	}
	req.Header.Set("User-Agent", ua)
	if part != "" {
		req.Header.Set("Range", part)
	}
	// A session that ends from here on finds the request counted, and
	// so puts itself among those whose answers are closing, which the
	// stream that replaces it waits for; one that ended already is not asked
	// for. Either way the source never sees a request that the hub has
	// ended, a moment before its cancel lands.
	if !h.countUpstream(s) {
		return nil, errEnded
	}
	resp, err := h.clientFor(s).Do(req)
	if err != nil {
		s.upstream.Add(-1)
		return nil, fetchError(err)
	}
	resp = opened(s, resp, conn)
	if resp.StatusCode != http.StatusOK && !(part != "" && resp.StatusCode == http.StatusPartialContent) {
		resp.Body.Close()
		return nil, &statusError{code: resp.StatusCode, status: resp.Status, size: resp.Header.Get("Content-Range")}
	}
	return resp, nil
}

// clientFor returns the client for s's upstream requests: one that reaches
// public addresses only for a source that says so (D121).
func (h *Hub) clientFor(s *session) *http.Client {
	return netguard.Client(h.client, h.source(s.sourceID).PublicOnly)
}

// isPlaylist reports whether an upstream response is an HLS playlist: by its
// content type, its address, or its first bytes, since servers often label
// playlists as text or binary.
func isPlaylist(resp *http.Response, body *bufio.Reader) bool {
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch strings.ToLower(mt) {
	case "application/vnd.apple.mpegurl", "application/x-mpegurl", "audio/mpegurl", "audio/x-mpegurl":
		return true
	}
	if strings.EqualFold(path.Ext(resp.Request.URL.Path), ".m3u8") {
		return true
	}
	start, _ := body.Peek(64)
	return hls.IsPlaylist(start)
}

var errPlaylistTooLarge = errors.New("the playlist is too large")

// readPlaylist reads an HLS playlist of at most maxPlaylistBytes.
func readPlaylist(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxPlaylistBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPlaylistBytes {
		return nil, errPlaylistTooLarge
	}
	return data, nil
}

// playlistAddresses counts the addresses that a playlist lists, as
// writePlaylist finds them: its lines that are not tags, and the URI
// attributes of its tags. Each costs writePlaylist a resource, under the
// hub's lock, and a line of its own in what it writes.
func playlistAddresses(data []byte) int {
	n := 0
	for line := range bytes.Lines(data) {
		switch line = bytes.TrimSpace(line); {
		case len(line) == 0:
		case line[0] == '#':
			n += bytes.Count(line, []byte(`URI="`))
		default:
			n++
		}
	}
	return n
}

// uriAttr matches the URI attribute of an HLS tag, such as #EXT-X-KEY.
var uriAttr = regexp.MustCompile(`URI="([^"]*)"`)

// writePlaylist sends an HLS playlist with every address in it, resolved
// against base, replaced by a hub resource of s.
func (h *Hub) writePlaylist(w http.ResponseWriter, s *session, base *url.URL, data []byte) {
	h.mu.Lock()
	s.hls = true
	var out strings.Builder
	ranged := false // the next segment is a part of its file
	for line := range strings.Lines(string(data)) {
		text := strings.TrimRight(line, "\r\n")
		trimmed := strings.TrimSpace(text)
		switch {
		case trimmed == "":
			out.WriteString(text)
		case strings.HasPrefix(trimmed, "#"):
			// #EXT-X-BYTERANGE says so of the segment that follows it, and
			// a BYTERANGE attribute, as of #EXT-X-MAP, of the tag's own.
			part := strings.Contains(trimmed, "BYTERANGE")
			ranged = ranged || strings.HasPrefix(trimmed, "#EXT-X-BYTERANGE:")
			out.WriteString(uriAttr.ReplaceAllStringFunc(text, func(m string) string {
				uri := uriAttr.FindStringSubmatch(m)[1]
				if p, ok := h.resourcePath(s, base, uri, part); ok {
					return `URI="` + p + `"`
				}
				return `URI=""`
			}))
		default:
			if p, ok := h.resourcePath(s, base, trimmed, ranged); ok {
				out.WriteString(p)
			}
			ranged = false
		}
		out.WriteString("\n")
	}
	h.mu.Unlock()

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = io.WriteString(w, out.String())
}

// resourcePath returns the hub path for ref, an address in a playlist of s
// relative to base, of which the playlist lists a part if ranged is set.
// Only http and https addresses are served. It needs h.mu.
func (h *Hub) resourcePath(s *session, base *url.URL, ref string, ranged bool) (string, bool) {
	u, err := base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	target := u.String()
	n, ok := s.indexes[target]
	if !ok {
		n = s.next
		s.next++
		s.resources[n] = resource{target: target, ranged: ranged}
		s.indexes[target] = n
		if old, ok := s.resources[n-maxResources]; ok {
			delete(s.resources, n-maxResources)
			delete(s.indexes, old.target)
		}
	} else if ranged {
		res := s.resources[n]
		res.ranged = true
		s.resources[n] = res
	}
	return "/live/" + s.token + "/r/" + strconv.Itoa(n) + extension(u.Path), true
}

// extension returns the extension of p if it is short and plain, such as
// .ts, .aac or .m3u8, which some players look at; "" otherwise.
func extension(p string) string {
	ext := strings.ToLower(path.Ext(p))
	if len(ext) < 2 || len(ext) > 6 {
		return ""
	}
	for _, r := range ext[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return ext
}

// liveSilence is how long a live stream's source may send nothing before
// the hub ends the request. A variable so that tests can shorten it.
var liveSilence = 30 * time.Second

// silentBody closes an answer from a source that sends nothing for a
// while, which makes its reader's next read fail. Only the time spent
// waiting for the source counts.
type silentBody struct {
	rc    io.ReadCloser
	wait  time.Duration
	timer *time.Timer
	fired atomic.Bool
}

func newSilentBody(rc io.ReadCloser, wait time.Duration) *silentBody {
	b := &silentBody{rc: rc, wait: wait}
	b.timer = time.AfterFunc(wait, func() {
		b.fired.Store(true)
		_ = rc.Close()
	})
	b.timer.Stop()
	return b
}

func (b *silentBody) Read(p []byte) (int, error) {
	b.timer.Reset(b.wait)
	n, err := b.rc.Read(p)
	b.timer.Stop()
	return n, err
}

func (b *silentBody) Close() error {
	b.timer.Stop()
	return b.rc.Close()
}
