// SPDX-License-Identifier: AGPL-3.0-or-later

// Package xmltv reads XMLTV guides as a stream, a channel or a programme at
// a time, so that a guide of any size takes little memory. It reads what
// Overscan shows: channels with their names and first icon, and programmes
// with their times, title, subtitle, description and first category. The format is
// the XMLTV project's (xmltv.dtd); guides in the wild bend it, so the
// reader is lenient where it can be and skips what it cannot read.
package xmltv

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"

	"overscan.gureet.ca/internal/textclean"
)

// Limits on what one element may hold. Longer text is cut, and a longer
// address left out.
const (
	MaxIDLen    = 200  // bytes of a channel ID
	MaxNameLen  = 200  // bytes of a name, title, subtitle or category
	MaxDescLen  = 1000 // bytes of a description
	MaxIconLen  = 2048 // bytes of an icon's address
	maxNames    = 8    // display names kept for a channel
	maxElements = 64   // nested elements skipped inside one programme
)

// Limits on a guide's XML as a whole. The XML reader holds each token whole
// while it reads it, and remembers the name of every element that is open,
// with the name spaces that its attributes declare, so these keep what a
// read holds small, whatever a guide sends. A guide past one of them is not
// read. A tag's attributes are counted once the reader has read it whole,
// which takes at most about 25 MiB for a tag of 1 MiB of short ones.
const (
	MaxTokenLen = 1 << 20 // bytes of a run of text, a tag, a comment or any other token
	maxDepth    = 64      // elements open at once
	maxAttrs    = 64      // attributes of one element
	maxTagName  = 256     // bytes of the name of an element or an attribute, or of a name space it declares
)

// Why a guide past the limits is not read.
var (
	errTokenTooLong = fmt.Errorf("the guide holds a text or a tag longer than %d MiB", MaxTokenLen>>20)
	errTooDeep      = fmt.Errorf("the guide's elements nest more than %d deep", maxDepth)
	errTooManyAttrs = fmt.Errorf("an element of the guide has more than %d attributes", maxAttrs)
	errLongTagName  = fmt.Errorf("an element of the guide has a name or a name space longer than %d bytes", maxTagName)
)

// Channel is a channel of the guide.
type Channel struct {
	ID    string
	Names []string // its display names, in order
	Icon  string   // the address of its first icon, an http or https one; "" if none
}

// Programme is one broadcast on a channel of the guide.
type Programme struct {
	Channel     string // the channel's ID
	Start, Stop time.Time
	Title       string
	SubTitle    string
	Desc        string
	Category    string // the first one, "" if none
}

// Handler receives what Parse reads. Returning an error stops the parse
// with that error.
type Handler struct {
	Channel   func(Channel) error
	Programme func(Programme) error
}

// Open returns a reader of a guide's XML: r as it is, or decompressed if it
// is gzip, which guides often are, whatever their address says.
func Open(r io.Reader) (io.Reader, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	magic, err := br.Peek(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("the guide's gzip is not valid: %w", err)
		}
		zr.Multistream(true)
		return zr, nil
	}
	return br, nil
}

// ErrNotXMLTV is returned for a document that is not an XMLTV guide.
var ErrNotXMLTV = errors.New("the guide is not XMLTV")

// Parse reads an XMLTV guide from r, which Open has unpacked, and calls h
// for each channel and each programme with a channel, a title and a start.
// A programme without a stop, or whose stop is not after its start, ends
// when the next programme on its channel starts; Parse cannot know that,
// so it passes Stop as the zero time and the caller decides. It returns how
// many programmes it skipped because they could not be read.
func Parse(r io.Reader, h Handler) (skipped int, err error) {
	in := &counter{r: bufio.NewReaderSize(r, 32<<10)}
	d := xml.NewDecoder(in)
	d.Strict = false
	d.AutoClose = xml.HTMLAutoClose
	d.Entity = xml.HTMLEntity
	// Go's XML reader asks for a reader at each declaration of an
	// encoding, and a reader on top of a reader for each: only the first
	// counts, and the rest leave the guide read as it is.
	declared := false
	var refused error
	d.CharsetReader = func(charset string, r io.Reader) (io.Reader, error) {
		if declared {
			return r, nil
		}
		declared = true
		out, err := charsetReader(charset, r)
		refused = err
		return out, err
	}
	p := &parser{d: d, in: in}
	sawTV := false
	for {
		tok, err := p.token()
		if errors.Is(err, io.EOF) {
			if !sawTV {
				return skipped, ErrNotXMLTV
			}
			return skipped, nil
		}
		if refused != nil {
			return skipped, refused
		}
		if err != nil {
			// Before the guide's tv element, what cannot be read is no
			// guide, unless it is past a limit, or what the guide is read
			// from failed, as one that runs past a cap does.
			if !sawTV && !isLimit(err) && (p.in.err == nil || !errors.Is(err, p.in.err)) {
				return skipped, ErrNotXMLTV
			}
			return skipped, broken(err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "tv":
			sawTV = true
		case "channel":
			if !sawTV {
				return skipped, ErrNotXMLTV
			}
			c, err := p.readChannel(start)
			if err != nil {
				return skipped, err
			}
			if c.ID != "" && h.Channel != nil {
				if err := h.Channel(c); err != nil {
					return skipped, err
				}
			}
		case "programme":
			if !sawTV {
				return skipped, ErrNotXMLTV
			}
			prog, ok, err := p.readProgramme(start)
			if err != nil {
				return skipped, err
			}
			if !ok {
				skipped++
				continue
			}
			if h.Programme != nil {
				if err := h.Programme(prog); err != nil {
					return skipped, err
				}
			}
		default:
			if !sawTV {
				return skipped, ErrNotXMLTV
			}
			if err := p.skip(); err != nil {
				return skipped, broken(err)
			}
		}
	}
}

// parser reads a guide's tokens, within the limits on a guide's XML.
type parser struct {
	d     *xml.Decoder
	in    *counter
	depth int // elements open
}

// token returns the guide's next token.
func (p *parser) token() (xml.Token, error) {
	tok, err := p.d.Token()
	p.in.n = 0
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case xml.StartElement:
		if p.depth++; p.depth > maxDepth {
			return nil, errTooDeep
		}
		if len(t.Attr) > maxAttrs {
			return nil, errTooManyAttrs
		}
		if longName(t.Name) {
			return nil, errLongTagName
		}
		for _, a := range t.Attr {
			declares := a.Name.Space == "xmlns" || a.Name.Space == "" && a.Name.Local == "xmlns"
			if longName(a.Name) || declares && len(a.Value) > maxTagName {
				return nil, errLongTagName
			}
		}
	case xml.EndElement:
		p.depth--
	}
	return tok, nil
}

// skip reads past the rest of the element just started.
func (p *parser) skip() error {
	for depth := 1; depth > 0; {
		tok, err := p.token()
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

// broken is the error for a guide whose XML cannot be read on: one past a
// limit says so, any other breaks off.
func broken(err error) error {
	if isLimit(err) {
		return err
	}
	return fmt.Errorf("the guide's XML breaks off: %w", err)
}

// isLimit reports whether err is that a guide is past a limit on its XML.
func isLimit(err error) bool {
	return errors.Is(err, errTokenTooLong) || errors.Is(err, errTooDeep) || errors.Is(err, errTooManyAttrs) ||
		errors.Is(err, errLongTagName)
}

// longName reports whether a name of the guide's XML is past maxTagName.
func longName(n xml.Name) bool {
	return len(n.Local) > maxTagName || len(n.Space) > maxTagName
}

// counter is what the XML reader reads from. It counts the bytes read since
// the reader last gave a token, and fails past MaxTokenLen, so that no token
// is held whole beyond it. It reads by the byte, so the XML reader keeps no
// buffer of its own, and what it counts is what the token holds, to within
// a byte; a guide in another encoding is read through buffers of a few KiB more.
type counter struct {
	r   *bufio.Reader
	n   int
	err error // what reading from r failed with, other than its end
}

func (c *counter) ReadByte() (byte, error) {
	if c.n >= MaxTokenLen {
		return 0, errTokenTooLong
	}
	b, err := c.r.ReadByte()
	if err == nil {
		c.n++
	}
	return b, c.failed(err)
}

func (c *counter) Read(b []byte) (int, error) {
	if c.n >= MaxTokenLen {
		return 0, errTokenTooLong
	}
	n, err := c.r.Read(b[:min(len(b), MaxTokenLen-c.n)])
	c.n += n
	return n, c.failed(err)
}

func (c *counter) failed(err error) error {
	if err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
	return err
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (p *parser) readChannel(start xml.StartElement) (Channel, error) {
	c := Channel{ID: Clean(attr(start, "id"), MaxIDLen)}
	err := p.children(func(e xml.StartElement) error {
		if e.Name.Local == "icon" {
			if c.Icon == "" {
				c.Icon = iconAddress(attr(e, "src"))
			}
			return p.skip()
		}
		if e.Name.Local != "display-name" {
			return p.skip()
		}
		text, err := p.elementText()
		if err != nil {
			return err
		}
		if name := Clean(text, MaxNameLen); name != "" && len(c.Names) < maxNames {
			c.Names = append(c.Names, name)
		}
		return nil
	})
	return c, err
}

// iconAddress returns an icon's src if it is an http or https address with
// a host, of at most MaxIconLen bytes and without spaces or control
// characters; "" otherwise.
func iconAddress(src string) string {
	src = strings.TrimSpace(src)
	if src == "" || len(src) > MaxIconLen || strings.ContainsFunc(src, func(r rune) bool { return r <= ' ' || r == 0x7f }) ||
		!utf8.ValidString(src) {
		return ""
	}
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return src
}

// readProgramme reads a programme, and reports whether it has what a guide
// needs: a channel, a start and a title.
func (p *parser) readProgramme(start xml.StartElement) (Programme, bool, error) {
	prog := Programme{Channel: Clean(attr(start, "channel"), MaxIDLen)}
	startAt, okStart := ParseTime(attr(start, "start"))
	stopAt, okStop := ParseTime(attr(start, "stop"))
	prog.Start = startAt
	if okStop && stopAt.After(startAt) {
		prog.Stop = stopAt
	}
	elements := 0
	err := p.children(func(e xml.StartElement) error {
		if elements++; elements > maxElements {
			return p.skip()
		}
		var dst *string
		limit := MaxNameLen
		switch e.Name.Local {
		case "title":
			dst = &prog.Title
		case "sub-title":
			dst = &prog.SubTitle
		case "desc":
			dst, limit = &prog.Desc, MaxDescLen
		case "category":
			dst = &prog.Category
		default:
			return p.skip()
		}
		text, err := p.elementText()
		if err != nil {
			return err
		}
		if *dst == "" {
			*dst = Clean(text, limit)
		}
		return nil
	})
	if err != nil {
		return prog, false, err
	}
	return prog, prog.Channel != "" && okStart && prog.Title != "", nil
}

// children calls fn for each child element of the element just started,
// until its end. fn must consume the child, by reading it or skipping it.
func (p *parser) children(fn func(xml.StartElement) error) error {
	for {
		tok, err := p.token()
		if err != nil {
			return broken(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := fn(t); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

// elementText returns the text of the element just started, its children's
// included, up to its end, and at most 4*MaxDescLen bytes of it, which is
// more than Clean keeps.
func (p *parser) elementText() (string, error) {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := p.token()
		if err != nil {
			return "", broken(err)
		}
		switch t := tok.(type) {
		case xml.CharData:
			if room := 4*MaxDescLen - b.Len(); room > 0 {
				b.Write(t[:min(len(t), room)])
			}
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return b.String(), nil
}

// Clean makes text fit to show and store: valid UTF-8 on one line, without
// control characters, spaces collapsed, cut to at most n bytes.
func Clean(s string, n int) string { return textclean.Clean(s, n) }

// ParseTime reads an XMLTV time: YYYYMMDDhhmmss, or a shorter start of it
// down to the minute, then an optional zone as an offset such as +0100 or
// -05:30, or UTC or GMT. Without a zone, the time is UTC. A named zone
// other than UTC and GMT is not read.
func ParseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	digits := 0
	for digits < len(s) && digits < 14 && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits != 12 && digits != 14 {
		return time.Time{}, false
	}
	layout := "200601021504"
	if digits == 14 {
		layout = "20060102150405"
	}
	t, err := time.Parse(layout, s[:digits])
	if err != nil {
		return time.Time{}, false
	}
	zone := strings.TrimSpace(s[digits:])
	switch {
	case zone == "", strings.EqualFold(zone, "UTC"), strings.EqualFold(zone, "GMT"), zone == "Z":
		return t, true
	case len(zone) >= 5 && (zone[0] == '+' || zone[0] == '-'):
		hhmm := strings.Replace(zone[1:], ":", "", 1)
		if len(hhmm) != 4 || strings.Trim(hhmm, "0123456789") != "" {
			return time.Time{}, false
		}
		h := int(hhmm[0]-'0')*10 + int(hhmm[1]-'0')
		m := int(hhmm[2]-'0')*10 + int(hhmm[3]-'0')
		if h > 14 || m > 59 {
			return time.Time{}, false
		}
		offset := time.Duration(h)*time.Hour + time.Duration(m)*time.Minute
		if zone[0] == '+' {
			return t.Add(-offset), true
		}
		return t.Add(offset), true
	}
	return time.Time{}, false
}

// errEncoding is the error for a guide in an encoding that is not known.
type errEncoding string

func (e errEncoding) Error() string {
	return fmt.Sprintf("the guide is in the encoding %q, which Overscan cannot read", string(e))
}

// charsetReader returns a reader of r, which is in the encoding that a
// guide declares, as UTF-8: any of those that browsers know.
func charsetReader(charset string, r io.Reader) (io.Reader, error) {
	label := strings.ToLower(strings.TrimSpace(charset))
	switch label {
	case "us-ascii", "ascii":
		// Some guides that say so are in UTF-8.
		return r, nil
	case "iso8859-1", "latin-1":
		label = "iso-8859-1"
	}
	e, err := htmlindex.Get(label)
	if err != nil || e == encoding.Replacement {
		return nil, errEncoding(Clean(charset, 40))
	}
	// A guide whose declaration could be read a byte at a time is not in
	// UTF-16, whatever it says, and is taken for UTF-8.
	if name, _ := htmlindex.Name(e); name == "utf-8" || strings.HasPrefix(name, "utf-16") {
		return r, nil
	}
	return transform.NewReader(r, e.NewDecoder()), nil
}
