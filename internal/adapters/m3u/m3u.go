// SPDX-License-Identifier: AGPL-3.0-or-later

// Package m3u reads extended M3U playlists, the format IPTV providers and
// tools publish: an #EXTM3U header, then for each stream an #EXTINF line with
// attributes and a title, followed by the stream's address.
package m3u

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MaxLineLen is the longest line that Parse reads, in bytes, with its end.
// Longer ones hold a picture written out in place of its address, as a rule.
const MaxLineLen = 64 << 10

// ErrNotPlaylist is returned for input that does not start with #EXTM3U,
// such as an error page served in place of a playlist.
var ErrNotPlaylist = errors.New("m3u: not an extended M3U playlist")

// Header holds the attributes of the #EXTM3U line, such as url-tvg.
type Header struct {
	Attrs map[string]string
	// TooLong is the number of entries left out because their #EXTINF line
	// or their address is longer than MaxLineLen.
	TooLong int
}

// Entry is one stream of a playlist.
type Entry struct {
	// Title is the text after the last comma of the #EXTINF line.
	Title string
	// Attrs are the #EXTINF attributes, with lower-case names: tvg-id,
	// tvg-name, tvg-logo, tvg-chno, group-title, catchup-days and so on.
	Attrs map[string]string
	// Group is group-title, or else the #EXTGRP line before the address.
	Group string
	// URL is the stream's address, as written.
	URL string
	// Line is the line number of the #EXTINF line, for messages.
	Line int
	// Header are the #EXTM3U line's attributes, the same map for every
	// entry, for a caller that makes what it keeps as the entries come.
	Header map[string]string
}

// Parse reads a playlist from r and calls fn for each entry, in order. A
// stream address without an #EXTINF line before it is skipped, and so is an
// entry with a line longer than MaxLineLen. Parse stops at the first error
// fn returns, and returns it.
func Parse(r io.Reader, fn func(Entry) error) (Header, error) {
	lines := bufio.NewReaderSize(r, MaxLineLen)
	var header Header
	var pending *Entry
	n := 0
	sawHeader := false
	for {
		text, tooLong, err := readLine(lines)
		if err != nil && err != io.EOF {
			return header, fmt.Errorf("m3u: %w", err)
		}
		if err == io.EOF && text == "" {
			break
		}
		n++
		line := strings.TrimSpace(text)
		if n == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if line == "" {
			continue
		}
		if !sawHeader {
			if !hasTag(line, "#EXTM3U") {
				return Header{}, ErrNotPlaylist
			}
			if tooLong {
				line = "#EXTM3U"
			}
			_, header.Attrs = parseAttrs(line[len("#EXTM3U"):])
			sawHeader = true
			continue
		}
		if tooLong {
			switch {
			case hasTag(line, "#EXTINF:"):
				header.TooLong++
				pending = nil
			case !strings.HasPrefix(line, "#") && pending != nil:
				header.TooLong++
				pending = nil
			}
			continue
		}
		switch {
		case hasTag(line, "#EXTINF:"):
			title, attrs := parseAttrs(line[len("#EXTINF:"):])
			pending = &Entry{Title: title, Attrs: attrs, Group: attrs["group-title"], Line: n, Header: header.Attrs}
		case hasTag(line, "#EXTGRP:"):
			if pending != nil && pending.Group == "" {
				pending.Group = strings.TrimSpace(line[len("#EXTGRP:"):])
			}
		case strings.HasPrefix(line, "#"):
			// Other tags (#EXTVLCOPT, #KODIPROP) and comments.
		default:
			if pending == nil {
				continue
			}
			pending.URL = line
			if err := fn(*pending); err != nil {
				return header, err
			}
			pending = nil
		}
	}
	if !sawHeader {
		return Header{}, ErrNotPlaylist
	}
	return header, nil
}

// readLine returns the next line, with its end. Of one that is longer than
// r's buffer it returns the start, and passes over the rest.
func readLine(r *bufio.Reader) (line string, tooLong bool, err error) {
	b, err := r.ReadSlice('\n')
	line = string(b)
	for err == bufio.ErrBufferFull {
		tooLong = true
		_, err = r.ReadSlice('\n')
	}
	return line, tooLong, err
}

// hasTag reports whether line starts with tag, ignoring case.
func hasTag(line, tag string) bool {
	return len(line) >= len(tag) && strings.EqualFold(line[:len(tag)], tag)
}

// parseAttrs parses what follows "#EXTINF:" (or "#EXTM3U"): a duration, then
// name=value attributes with values in double quotes or bare, then a comma
// and the title. Commas inside quotes belong to the value.
func parseAttrs(s string) (title string, attrs map[string]string) {
	attrs = map[string]string{}
	i := 0
	// The duration, such as -1 or 0, up to the first space or comma.
	for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != ',' {
		i++
	}
	for i < len(s) {
		switch s[i] {
		case ' ', '\t':
			i++
			continue
		case ',':
			return strings.TrimSpace(s[i+1:]), attrs
		}
		// A name, up to '=', a space or a comma.
		start := i
		for i < len(s) && s[i] != '=' && s[i] != ' ' && s[i] != '\t' && s[i] != ',' {
			i++
		}
		name := strings.ToLower(s[start:i])
		if i >= len(s) || s[i] != '=' {
			continue // a bare word: not an attribute
		}
		i++ // '='
		var value string
		if i < len(s) && s[i] == '"' {
			end := strings.IndexByte(s[i+1:], '"')
			if end < 0 {
				value, i = s[i+1:], len(s) // unterminated: the rest of the line
			} else {
				value, i = s[i+1:i+1+end], i+2+end
			}
		} else {
			start := i
			for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != ',' {
				i++
			}
			value = s[start:i]
		}
		if name != "" {
			attrs[name] = strings.TrimSpace(value)
		}
	}
	return "", attrs
}
