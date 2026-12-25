// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"database/sql"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"golang.org/x/text/unicode/norm"
)

// Fold returns text as searches compare it (D176): in lower case in every
// alphabet, without accents, and with the letters that have no accent to
// take off, such as ø, written as people type them without. A search folds
// both what is typed and the names it looks through, so "ecole" and "ÉCOLE"
// both find "École".
func Fold(text string) string {
	if isASCII(text) {
		return strings.ToLower(text)
	}
	var b strings.Builder
	b.Grow(len(text))
	// Taken apart, an accented letter is the letter and then its accent, and
	// letters of other shapes, such as raised or wide ones, are plain ones.
	for _, r := range norm.NFKD.String(text) {
		// The marks of the alphabets from Latin to Arabic can be left out in
		// writing. Those of the scripts after them, such as the vowels of
		// Thai, cannot.
		if r < 0x700 && unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if plain, ok := plainLetters[r]; ok {
			b.WriteString(plain)
		} else {
			b.WriteRune(r)
		}
	}
	return norm.NFC.String(b.String())
}

// plainLetters holds the lower-case letters that Unicode does not take
// apart, or that are written in two ways, and what Fold makes of them.
var plainLetters = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d", 'ð': "d", 'þ': "th", 'ı': "i", 'ħ': "h", 'ŧ': "t",
	'ς': "σ", // the sigma that ends a word
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// foldedColumn returns what the folded column of a row holds for its name:
// the folded name, or "" for a name in ASCII, in which SQLite's LIKE finds
// the same without it.
func foldedColumn(name string) string {
	if isASCII(name) {
		return ""
	}
	return Fold(name)
}

// The names that searches look through: of a title t and of a programme p,
// whose tables hold them folded, for there can be hundreds of thousands. In
// shorter lists, fold_name(name) folds each name as it is read.
const (
	titleFolded     = `iif(t.folded = '', t.name, t.folded)`
	programmeFolded = `iif(p.folded = '', p.title, p.folded)`
)

// likeText returns the LIKE pattern that finds text anywhere in a folded
// name, with its own wildcards escaped by a backslash.
func likeText(text string) string {
	return "%" + likeEscaper.Replace(Fold(text)) + "%"
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// openDB opens a database whose connections know fold_name, which queries
// and migrations use.
func openDB(dataSource string) (*sql.DB, error) {
	return driver.Open(dataSource, func(c *sqlite3.Conn) error {
		return c.CreateFunction("fold_name", 1, sqlite3.DETERMINISTIC|sqlite3.INNOCUOUS,
			func(ctx sqlite3.Context, arg ...sqlite3.Value) {
				ctx.ResultText(Fold(arg[0].Text()))
			})
	})
}
