// SPDX-License-Identifier: AGPL-3.0-or-later

package stalker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Live TV (section 4) and the guide (section 5).

const (
	// DefaultMaxListBytes is the most that a portal's whole list of channels
	// may hold, unless a client sets another limit: it is read as it comes
	// (D205).
	DefaultMaxListBytes = 512 << 20
	// MaxGuideBytes caps a guide read as it comes.
	MaxGuideBytes = 1 << 30
	// maxGuideValue caps a value of a guide, such as a programme, as it is
	// read: the JSON reader holds a value whole while it reads it. The cap
	// is about 1 MiB, and never more than 2 (valueReader).
	maxGuideValue = 1 << 20
	// pagePause is the wait between the pages of a list read one after the
	// other, so that a list of channels read a page at a time does not
	// look like a crawl (D22).
	pagePause = 500 * time.Millisecond
)

// Genre is a genre of channels, or a category of films or series, that a
// portal lists.
type Genre struct {
	ID    string
	Title string
	// Censored is a genre of channels that the portal marks for adults
	// (section 4).
	Censored bool
}

// genreJSON is a genre or a category as a portal sends it.
type genreJSON struct {
	ID       text `json:"id"`
	Title    text `json:"title"`
	Censored flag `json:"censored"`
}

func genres(items list[genreJSON]) []Genre {
	out := []Genre{}
	for _, g := range items {
		id, title := strings.TrimSpace(string(g.ID)), strings.TrimSpace(string(g.Title))
		if id == "" || id == "*" || title == "" {
			continue
		}
		out = append(out, Genre{ID: id, Title: title, Censored: bool(g.Censored)})
	}
	return out
}

// Genres returns the portal's genres of channels, without "All" (section
// 4).
func (c *Client) Genres(ctx context.Context) ([]Genre, error) {
	var items list[genreJSON]
	if err := c.call(ctx, "itv", "get_genres", nil, &items); err != nil {
		return nil, err
	}
	return genres(items), nil
}

// Channel is a channel that a portal lists (section 4).
type Channel struct {
	ID      string // the portal's ID for it
	Name    string
	Number  int    // 0 if the portal gives none
	Cmd     string // what create_link takes to play it
	Logo    string // an absolute address, "" if none
	GenreID string
	XMLTVID string
	// Censored is a channel the portal marks for adults.
	Censored bool
	// ArchiveHours is how many hours of catch-up the portal keeps of it, 0
	// for none.
	ArchiveHours int
}

// channelJSON is a channel as a portal sends it.
type channelJSON struct {
	ID              text   `json:"id"`
	Name            text   `json:"name"`
	Number          number `json:"number"`
	Cmd             text   `json:"cmd"`
	Logo            text   `json:"logo"`
	GenreID         text   `json:"tv_genre_id"`
	XMLTVID         text   `json:"xmltv_id"`
	Censored        flag   `json:"censored"`
	TVArchive       flag   `json:"tv_archive"`
	EnableTVArchive flag   `json:"enable_tv_archive"`
	Archive         flag   `json:"archive"`
	ArchiveDuration number `json:"tv_archive_duration"`
}

func (c *Client) channel(ch channelJSON) (Channel, bool) {
	out := Channel{
		ID:      strings.TrimSpace(string(ch.ID)),
		Name:    strings.TrimSpace(string(ch.Name)),
		Cmd:     strings.TrimSpace(string(ch.Cmd)),
		Logo:    c.resolve(string(ch.Logo)),
		GenreID: strings.TrimSpace(string(ch.GenreID)),
		XMLTVID: strings.TrimSpace(string(ch.XMLTVID)),
	}
	if out.ID == "" || out.Cmd == "" || len(out.Cmd) > 4096 {
		return Channel{}, false
	}
	if ch.Number > 0 && ch.Number < 1_000_000 {
		out.Number = int(ch.Number)
	}
	out.Censored = bool(ch.Censored)
	if (ch.TVArchive || ch.EnableTVArchive || ch.Archive) && ch.ArchiveDuration > 0 && ch.ArchiveDuration < 24*365 {
		out.ArchiveHours = int(ch.ArchiveDuration)
	}
	return out, true
}

// Channels calls each with every channel of the portal that can be read, each
// ID once, in the portal's order, as the answer comes, so that a long list is
// never held whole: itv/get_all_channels, or where the portal lacks it,
// itv/get_ordered_list a page at a time (section 4). It returns how many
// entries it left out. An error from each stops the read and is returned.
func (c *Client) Channels(ctx context.Context, each func(Channel) error) (int, error) {
	seen := map[string]bool{}
	skipped := 0
	keep := func(it channelJSON) error {
		ch, ok := c.channel(it)
		if !ok || seen[ch.ID] {
			skipped++
			return nil
		}
		seen[ch.ID] = true
		return each(ch)
	}
	var body io.ReadCloser
	err := c.withSession(ctx, func(s session) (err error) {
		body, err = c.open(ctx, s, "itv", "get_all_channels", nil, c.MaxListBytes)
		return err
	})
	if errors.Is(err, ErrNoAction) {
		err = c.orderedChannels(ctx, keep)
		return skipped, err
	}
	if err != nil {
		return 0, err
	}
	defer body.Close()
	err = readAllChannels(body, keep)
	return skipped, err
}

// readAllChannels reads {"js":{"data":[channel, ...]}} a channel at a time.
// A portal without channels may send false, null or an empty list for the
// data, or for js. An item that is not a channel is left out.
func readAllChannels(r io.Reader, each func(channelJSON) error) error {
	dec := newGuideDecoder(r)
	broken := func(err error) error { return streamError("itv/get_all_channels", err) }
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return broken(err)
	}
	// member reads the members of the object that dec has entered to its
	// end, and calls found at the value of the one called name.
	member := func(name string, found func() error) (bool, error) {
		there := false
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return there, broken(err)
			}
			if key == name && !there {
				there = true
				if err := found(); err != nil {
					return there, err
				}
				continue
			}
			var other json.RawMessage
			if err := dec.Decode(&other); err != nil {
				return there, broken(err)
			}
		}
		if _, err := dec.Token(); err != nil { // the closing }
			return there, broken(err)
		}
		return there, nil
	}
	channels := func() error {
		tok, err := dec.Token()
		if err != nil {
			return broken(err)
		}
		switch tok {
		case json.Delim('{'):
			if err := skipTokens(dec); err != nil {
				return broken(err)
			}
			return nil
		case json.Delim('['):
		default:
			return nil // false, null or a text: none
		}
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return broken(err)
			}
			var ch channelJSON
			if json.Unmarshal(raw, &ch) != nil {
				continue
			}
			if err := each(ch); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil { // the closing ]
			return broken(err)
		}
		return nil
	}
	js, err := member("js", func() error {
		tok, err := dec.Token()
		if err != nil {
			return broken(err)
		}
		switch tok {
		case json.Delim('{'):
			_, err := member("data", channels)
			return err
		case json.Delim('['):
			if dec.More() {
				return broken(nil) // a list of something else
			}
			if err := skipTokens(dec); err != nil {
				return broken(err)
			}
			return nil
		case nil, false, "":
			return nil
		}
		return broken(nil)
	})
	if err == nil && !js {
		err = broken(nil)
	}
	return err
}

// pageJSON is a page of a list (section 1). TotalItems is 0 where the
// portal leaves it out.
type pageJSON[T any] struct {
	TotalItems   number  `json:"total_items"`
	MaxPageItems number  `json:"max_page_items"`
	Data         list[T] `json:"data"`
}

// orderedChannels reads the channels a page at a time, by number, with a
// pause between pages, until it has as many as the portal says there are, or
// a page brings none that the pages before did not, and calls each with
// every one.
func (c *Client) orderedChannels(ctx context.Context, each func(channelJSON) error) error {
	seen := map[text]bool{}
	read := 0
	for p := 1; ; p++ {
		var page pageJSON[channelJSON]
		err := c.call(ctx, "itv", "get_ordered_list", url.Values{"genre": {"*"}, "p": {strconv.Itoa(p)},
			"sortby": {"number"}, "fav": {"0"}, "hd": {"0"}}, &page)
		if err != nil {
			return err
		}
		before := len(seen)
		for _, it := range page.Data {
			seen[it.ID] = true
		}
		if len(seen) == before {
			return nil
		}
		for _, it := range page.Data {
			if err := each(it); err != nil {
				return err
			}
		}
		read += len(page.Data)
		if page.TotalItems > 0 && int64(read) >= int64(page.TotalItems) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pagePause):
		}
	}
}

// linkJSON is create_link's answer (section 4).
type linkJSON struct {
	Cmd   text `json:"cmd"`
	Error text `json:"error"`
}

// commandAddress returns the address in a cmd, without the player's name
// that may come before it ("ffmpeg http://…"). An address, or a path on the
// portal, runs to the end of the cmd, since a file's name may hold spaces,
// which are escaped. Anything else gives the cmd's last word.
func commandAddress(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	address := cmd
	if !isAddress(address) {
		_, rest, _ := strings.Cut(cmd, " ")
		address = strings.TrimSpace(rest)
	}
	if !isAddress(address) {
		fields := strings.Fields(cmd)
		if len(fields) == 0 {
			return ""
		}
		return fields[len(fields)-1]
	}
	return strings.ReplaceAll(address, " ", "%20")
}

// isAddress reports whether s starts as an http or https address or as a
// path does.
func isAddress(s string) bool {
	return strings.HasPrefix(s, "/") || isHTTP(s)
}

// isHTTP reports whether s starts as an http or https address does.
func isHTTP(s string) bool {
	scheme, _, ok := strings.Cut(s, "://")
	return ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

// link returns the address in create_link's answer, which may be a path on
// the portal (section 6), or the portal's reason for giving none.
func (c *Client) link(answer linkJSON) (string, error) {
	if reason := strings.TrimSpace(string(answer.Error)); reason != "" {
		return "", &LinkError{Reason: clean(reason, 60)}
	}
	word := commandAddress(string(answer.Cmd))
	if word == "" {
		return "", &LinkError{Reason: "nothing_to_play"}
	}
	address := c.resolve(word)
	if address == "" {
		return "", errors.New("the portal's link is not an http or https address")
	}
	return address, nil
}

// ChannelLink asks the portal for the address that plays a channel now:
// itv/create_link with the channel's cmd (section 4). A *LinkError says why
// the portal gave none.
func (c *Client) ChannelLink(ctx context.Context, cmd string) (string, error) {
	var answer linkJSON
	err := c.call(ctx, "itv", "create_link", url.Values{"cmd": {cmd}, "series": {""}, "forced_storage": {"undefined"},
		"disable_ad": {"0"}, "download": {"0"}, "force_ch_link_check": {""}}, &answer)
	if err != nil {
		return "", err
	}
	return c.link(answer)
}

// Programme is a programme in a portal's guide (section 5).
type Programme struct {
	ID          string
	Title       string
	Description string
	Category    string
	Start, Stop time.Time
	Archived    bool // mark_archive: it can be played from the archive
}

// programmeJSON is a programme as a portal sends it.
type programmeJSON struct {
	ID          text   `json:"id"`
	Name        text   `json:"name"`
	Descr       text   `json:"descr"`
	Category    text   `json:"category"`
	Start       number `json:"start_timestamp"`
	Stop        number `json:"stop_timestamp"`
	MarkArchive flag   `json:"mark_archive"`
}

// Guide reads the programmes of every channel over the next period hours,
// with itv/get_epg_info (section 5), and calls each with a channel's ID and
// one of its programmes, as the answer comes, so that a large guide is
// never held whole. Programmes without a name or a time are left out, and
// counted in what it returns.
func (c *Client) Guide(ctx context.Context, hours int, each func(channelID string, p Programme) error) (int, error) {
	var body io.ReadCloser
	err := c.withSession(ctx, func(s session) error {
		var err error
		body, err = c.open(ctx, s, "itv", "get_epg_info", url.Values{"period": {strconv.Itoa(hours)}}, MaxGuideBytes)
		return err
	})
	if err != nil {
		return 0, err
	}
	defer body.Close()
	skipped, err := readGuide(body, each)
	if errors.Is(err, errEmptyGuide) {
		err = nil
	}
	return skipped, err
}

// open makes a call whose answer is long, and returns the answer to be read
// as it comes, up to limit bytes, or errAuth if the portal refused the token.
func (c *Client) open(ctx context.Context, s session, module, action string, params url.Values, limit int64) (io.ReadCloser, error) {
	body, err := c.fetch(ctx, s.api, module, action, params, s.token)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(&capReader{r: body, left: limit})
	start, _ := r.Peek(32)
	if bytes.HasPrefix(bytes.TrimSpace(start), []byte("Authorization failed")) {
		body.Close()
		return nil, errAuth
	}
	return struct {
		io.Reader
		io.Closer
	}{r, body}, nil
}

// errGuideValue is the error for a guide, or a list of channels, with a
// value longer than maxGuideValue.
var errGuideValue = fmt.Errorf("a value of the portal's answer, or the space between two, is longer than %d MiB", maxGuideValue>>20)

// guideDecoder reads the JSON of a guide or of a list of channels, with no value longer than
// maxGuideValue.
type guideDecoder struct {
	*json.Decoder
	in *valueReader
}

func newGuideDecoder(r io.Reader) guideDecoder {
	in := &valueReader{r: r}
	return guideDecoder{json.NewDecoder(in), in}
}

func (d guideDecoder) Token() (json.Token, error) {
	tok, err := d.Decoder.Token()
	d.in.n = 0
	return tok, err
}

func (d guideDecoder) Decode(v any) error {
	err := d.Decoder.Decode(v)
	d.in.n = 0
	return err
}

// valueReader is what a guide's JSON reader reads from. It counts the
// bytes read since the reader last gave a token or a value, and fails past
// maxGuideValue, so that no value is held whole beyond it. The reader
// reads ahead into a buffer of its own, so it may hold the start of the
// next value before the count starts again: at most what it read while
// the value before was counted. So a value may be read whole up to twice
// maxGuideValue, and the count is short of a value's length by what was
// read ahead, which a guide of short values keeps small.
type valueReader struct {
	r io.Reader
	n int
}

func (v *valueReader) Read(p []byte) (int, error) {
	if v.n >= maxGuideValue {
		return 0, errGuideValue
	}
	n, err := v.r.Read(p[:min(len(p), maxGuideValue-v.n)])
	v.n += n
	return n, err
}

// guideError is the error for a guide that cannot be read on: one past a
// cap says so, and any other is no JSON.
func guideError(err error) error { return streamError("itv/get_epg_info", err) }

// streamError is the same for the answer to any call that is read as it
// comes. One that the time ran out for says so too.
func streamError(what string, err error) error {
	for _, as := range []error{errGuideValue, ErrTooLarge, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, as) {
			return &requestError{what: what, err: err}
		}
	}
	return &requestError{what: what, err: ErrNotJSON}
}

// readGuide reads {"js":{"data":{"<channel>":[programme, ...], ...}}} a
// programme at a time.
func readGuide(r io.Reader, each func(string, Programme) error) (int, error) {
	dec := newGuideDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, guideError(err)
	}
	if err := enter(dec, "js"); err != nil {
		return 0, err
	}
	if err := enter(dec, "data"); err != nil {
		return 0, err
	}
	skipped := 0
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return skipped, guideError(err)
		}
		channelID, _ := key.(string)
		tok, err := dec.Token()
		if err != nil {
			return skipped, guideError(err)
		}
		if d, ok := tok.(json.Delim); !ok || d != '[' {
			if d == '{' {
				if err := skipRest(dec); err != nil {
					return skipped, err
				}
			}
			continue
		}
		for dec.More() {
			var p programmeJSON
			if err := dec.Decode(&p); err != nil {
				return skipped, guideError(err)
			}
			name := strings.TrimSpace(string(p.Name))
			if name == "" || p.Start <= 0 || p.Stop <= p.Start || p.Stop-p.Start > 7*24*3600 {
				skipped++
				continue
			}
			err := each(channelID, Programme{ID: strings.TrimSpace(string(p.ID)), Title: name,
				Description: strings.TrimSpace(string(p.Descr)), Category: strings.TrimSpace(string(p.Category)),
				Start: time.Unix(int64(p.Start), 0).UTC(), Stop: time.Unix(int64(p.Stop), 0).UTC(),
				Archived: bool(p.MarkArchive)})
			if err != nil {
				return skipped, err
			}
		}
		if _, err := dec.Token(); err != nil { // the closing ]
			return skipped, guideError(err)
		}
	}
	return skipped, nil
}

// enter moves dec, which is inside an object, into the object that is its
// member name. A member that is not an object, such as an empty list or
// false, or no such member, gives errEmptyGuide.
func enter(dec guideDecoder, name string) error {
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return guideError(err)
		}
		if key == name {
			tok, err := dec.Token()
			if err != nil {
				return guideError(err)
			}
			if d, ok := tok.(json.Delim); ok && d == '{' {
				return nil
			}
			if d, ok := tok.(json.Delim); ok && d == '[' {
				if err := skipRest(dec); err != nil {
					return err
				}
			}
			return errEmptyGuide
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return guideError(err)
		}
	}
	return errEmptyGuide
}

// errEmptyGuide is a guide whose data is not an object: an empty list,
// false or missing.
var errEmptyGuide = errors.New("the portal's guide is empty")

// skipRest reads the rest of the array or object that dec has entered.
func skipRest(dec guideDecoder) error {
	if err := skipTokens(dec); err != nil {
		return guideError(err)
	}
	return nil
}

// skipTokens is skipRest, with the reader's own errors.
func skipTokens(dec guideDecoder) error {
	for depth := 1; depth > 0; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '[' || d == '{' {
				depth++
			} else {
				depth--
			}
		}
	}
	return nil
}

// capReader fails once more than left bytes have been read, and drops the
// address from read errors.
type capReader struct {
	r    io.Reader
	left int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		err = withoutAddress(err)
	}
	return n, err
}
