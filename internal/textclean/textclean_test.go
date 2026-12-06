// SPDX-License-Identifier: AGPL-3.0-or-later

package textclean

import (
	"strings"
	"testing"
	"unicode"
)

// every mark that changes the direction of text.
func allMarks() string {
	var b strings.Builder
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.Is(unicode.Bidi_Control, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestMarksAreTakenOut(t *testing.T) {
	marks := allMarks()
	if len([]rune(marks)) != 12 {
		t.Fatalf("%d marks, want 12 (the embeddings, overrides, isolates, their endings and three direction marks)", len([]rune(marks)))
	}
	for _, r := range marks {
		in := "Evening " + string(r) + "News"
		if got := Marks(in); got != "Evening News" {
			t.Errorf("Marks(%+q) = %+q", in, got)
		}
		if got := Clean(in, 0); got != "Evening News" {
			t.Errorf("Clean(%+q) = %+q", in, got)
		}
	}
	if got := Marks("plain text, 日本語 and ñ"); got != "plain text, 日本語 and ñ" {
		t.Errorf("text without marks changed: %q", got)
	}
}

func TestClean(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"  two\t\nlines  here  ", 0, "two lines here"},
		{"bell\ain the name", 0, "bell in the name"},
		{"bad \xff byte", 0, "bad byte"},
		{"abcdef", 3, "abc"},
		{"abc def", 4, "abc"},
		{"naïve", 3, "na"}, // not in the middle of the ï
		{"日本語", 4, "日"},
		{"short", 10, "short"},
		{"", 5, ""},
	} {
		if got := Clean(c.in, c.n); got != c.want {
			t.Errorf("Clean(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
