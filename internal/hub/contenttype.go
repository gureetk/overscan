// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"errors"
	"mime"
	"net/http"
	"strings"
)

// The hub's answers come from Overscan's own address, which is the admin's
// too unless the admin has an address of its own (D44), and most of what
// they hold comes from a source. A browser that opened a stream's link
// would take a source's answer that calls itself a web page for a page of
// Overscan's. The hub therefore passes a source's content type on only
// when it names video, sound or what streams are made of, and tells a
// browser on every answer to take it for what it says it is, and for
// nothing that may run or load anything.

// unnamedType is the content type of an answer whose source named none,
// or one that the hub does not pass on: bytes, which a player looks into
// and a browser saves.
const unnamedType = "application/octet-stream"

// passedTypes are the content types, beside those of video and sound, that
// a source's answer keeps: those of streams, of their playlists and of
// their subtitles. A browser shows none of them as a page.
var passedTypes = map[string]bool{
	unnamedType:                     true,
	"application/vnd.apple.mpegurl": true,
	"application/x-mpegurl":         true,
	"application/mp4":               true,
	"application/ogg":               true,
	"text/vtt":                      true,
}

// contentType returns the content type that a player gets for an answer
// that its source named as named: the source's own for video, sound and
// passedTypes, and unnamedType for every other and for none. An answer of
// the hub's always names its content, since the server would otherwise
// name it by its first bytes, as a page if they look like one.
func contentType(named string) string {
	mt, _, err := mime.ParseMediaType(named)
	if err != nil && !errors.Is(err, mime.ErrInvalidMediaParameter) {
		return unnamedType
	}
	kind, sub, ok := strings.Cut(mt, "/")
	if !ok || sub == "" || !(kind == "video" || kind == "audio" || passedTypes[mt]) {
		return unnamedType
	}
	if err != nil {
		return mt // without the parameters that could not be read
	}
	return named
}

// guard sets the headers that keep a browser from taking an answer of the
// hub's for a page of Overscan's: it is to go by the content type alone,
// and what it shows of the answer may run and load nothing. Players do not
// read either header.
func guard(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
}

// passFileHeaders gives a player the headers of a source's answer with a
// file, from, that it needs: fileHeaders as they are, and the content type
// as contentType has it.
func passFileHeaders(to, from http.Header) {
	for _, k := range fileHeaders {
		if v := from.Get(k); v != "" {
			to.Set(k, v)
		}
	}
	to.Set("Content-Type", contentType(from.Get("Content-Type")))
}
