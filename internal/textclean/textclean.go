// SPDX-License-Identifier: AGPL-3.0-or-later

// Package textclean makes text that comes from sources fit to keep and
// show. One place does it, so that every reader of a source's names,
// titles and descriptions treats them alike: valid UTF-8 on one line,
// without control characters, and without the marks that change the
// direction of the text around them, which could make a line of the log or
// of the admin read otherwise than it is (docs/security.md).
package textclean

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Marks returns s without the marks that change the direction of text:
// the embeddings, overrides and isolates, their endings, and the direction
// marks themselves (Unicode's Bidi_Control). They show nothing, so they are
// left out and not replaced.
func Marks(s string) string {
	if !strings.ContainsFunc(s, isMark) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isMark(r) {
			return -1
		}
		return r
	}, s)
}

func isMark(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) }

// Clean returns s as valid UTF-8 on one line: the marks that change the
// direction of text are left out, and each run of white space and control
// characters is one space. It is cut to at most n bytes, at the end of a
// character, and trimmed; n of 0 or less sets no limit.
func Clean(s string, n int) string {
	s = Marks(strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if n <= 0 || len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n])
}
