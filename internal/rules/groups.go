// SPDX-License-Identifier: AGPL-3.0-or-later

package rules

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a lineup's group does with the channels in it (D186), whatever
// source each comes from: Names makes their names, and Failover makes the
// copies of a channel one channel, which plays the next copy when one does
// not start. The store runs both after the lineup's rules, for a group's
// own settings or else its lineup's.

// NoCopies is a Failover's Copies that keeps every channel apart.
const NoCopies = "none"

// Limits of a group's names.
const (
	MaxRemove    = 20 // texts to take out
	MaxShortName = 20 // characters of a source's short name
)

// Names says how a group's channels are named.
type Names struct {
	// Remove are texts to take out of the names, such as "UK |". Text
	// between slashes is a regular expression, as in a rule; other text is
	// found whatever its case, as whole words, with or without the spaces
	// around its marks.
	Remove []string `json:"remove,omitempty" yaml:"remove,omitempty"`
	// Prefix puts the short name of a channel's source before its name.
	Prefix bool `json:"prefix,omitempty" yaml:"prefix,omitempty"`
}

// Changes reports whether n changes any name.
func (n Names) Changes() bool { return n.Prefix || len(n.Remove) > 0 }

// Failover says which of a group's channels are copies of one, and which
// of them shows and plays first. The others are hidden, as its backups.
type Failover struct {
	// Copies is what copies have the same: NoCopies, ByWholeName, ByName
	// or ByGuide.
	Copies string `json:"copies" yaml:"copies"`
	// Sources are the IDs of the sources to play first, in that order;
	// those left out come after them. A lineup file names them instead, in
	// SourceNames.
	Sources     []int64  `json:"sources,omitempty" yaml:"-"`
	SourceNames []string `json:"-" yaml:"sources,omitempty"`
	// Prefer is the quality to play first among a source's own copies, as
	// a merge rule's: a word of QualityTags, or Best.
	Prefer string `json:"prefer,omitempty" yaml:"prefer,omitempty"`
}

// On reports whether f makes copies one channel.
func (f Failover) On() bool { return f.Copies != "" && f.Copies != NoCopies }

// Rule is the merge rule that finds the same copies and orders them the
// same way.
func (f Failover) Rule() Rule {
	return Rule{Action: Merge, Copies: f.Copies, Sources: f.Sources, SourceNames: f.SourceNames, Prefer: f.Prefer}
}

// CheckNames returns the names' settings, tidied, or the first mistake in
// them.
func CheckNames(n Names) (Names, error) {
	out := Names{Prefix: n.Prefix}
	for _, text := range n.Remove {
		if text = strings.TrimSpace(text); text == "" || slices.Contains(out.Remove, text) {
			continue
		}
		if err := checkText("text to take out", text, maxPattern); err != nil {
			return Names{}, err
		}
		if expr, ok := slashed(text); ok {
			if _, err := regexp.Compile("(?i)" + expr); err != nil {
				return Names{}, bad("The text to take out is not a regular expression that Overscan reads: %v.", err)
			}
		}
		out.Remove = append(out.Remove, text)
	}
	if len(out.Remove) > MaxRemove {
		return Names{}, bad("At most %d texts can be taken out of names.", MaxRemove)
	}
	return out, nil
}

// CheckFailover returns the settings of a failover, tidied, or the first
// mistake in them. One that is off keeps its order of sources and its
// quality, for when it is on again.
func CheckFailover(f Failover) (Failover, error) {
	off := false
	if c := strings.ToLower(strings.TrimSpace(f.Copies)); c == "" || c == NoCopies {
		off, f.Copies = true, ByName
	}
	r, err := Check(f.Rule())
	if err != nil {
		return Failover{}, err
	}
	out := Failover{Copies: r.Copies, Sources: r.Sources, SourceNames: r.SourceNames, Prefer: r.Prefer}
	if off {
		out.Copies = NoCopies
	}
	return out, nil
}

// CheckShortName returns a source's short name, tidied, or what is wrong
// with it. "" is none.
func CheckShortName(name string) (string, error) {
	name = strings.TrimSpace(name)
	return name, checkText("short name", name, MaxShortName)
}

// CompileNames returns what takes the texts of checked settings out of a
// name. A name that would be empty stays as it was, and a mark such as "|"
// that is left at an end where text was taken out goes too.
func CompileNames(n Names) (func(name string) string, error) {
	var takes []func(string) string
	for _, text := range n.Remove {
		var take func(string) string
		var err error
		if _, ok := slashed(text); ok {
			take, err = replacer(text, "")
		} else {
			take, err = taker(text)
		}
		if err != nil {
			return nil, err
		}
		takes = append(takes, take)
	}
	return func(name string) string {
		for _, take := range takes {
			name = take(name)
		}
		return name
	}, nil
}

// endMarks are the marks that separate a tag from a name. One that is left
// at the end of a name where a tag was goes with it.
const endMarks = " |¦│┃▎▏‖:;-–—•·"

// taker takes text out of names, as whole words, and tidies what is left.
func taker(text string) (func(string) string, error) {
	re, err := regexp.Compile("(?i)" + loosely(text))
	if err != nil {
		return nil, err
	}
	first, _ := utf8.DecodeRuneInString(text)
	last, _ := utf8.DecodeLastRuneInString(text)
	return func(name string) string {
		var b strings.Builder
		at, fromStart, toEnd := 0, false, false
		for _, loc := range re.FindAllStringIndex(name, -1) {
			before, _ := utf8.DecodeLastRuneInString(name[:loc[0]])
			after, _ := utf8.DecodeRuneInString(name[loc[1]:])
			if loc[0] == loc[1] || loc[0] > 0 && inWord(first) && inWord(before) || loc[1] < len(name) && inWord(last) && inWord(after) {
				continue // part of a longer word
			}
			b.WriteString(name[at:loc[0]])
			b.WriteByte(' ')
			at = loc[1]
			fromStart = fromStart || strings.TrimSpace(name[:loc[0]]) == ""
			toEnd = strings.TrimSpace(name[loc[1]:]) == ""
		}
		if at == 0 {
			return name
		}
		b.WriteString(name[at:])
		out := strings.Join(strings.Fields(b.String()), " ")
		if fromStart {
			out = strings.TrimLeft(out, endMarks)
		}
		if toEnd {
			out = strings.TrimRight(out, endMarks)
		}
		if out == "" {
			return name
		}
		return out
	}, nil
}

// loosely is a regular expression that finds text with any spaces, or
// none, around its marks, and any spaces between its words.
func loosely(text string) string {
	var b strings.Builder
	var last rune
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			space = last != 0
			continue
		}
		switch {
		case last == 0:
		case inWord(last) && inWord(r):
			if space {
				b.WriteString(`\s+`)
			}
		case space || inWord(last) != inWord(r):
			b.WriteString(`\s*`)
		}
		b.WriteString(regexp.QuoteMeta(string(r)))
		last, space = r, false
	}
	return b.String()
}

// inWord reports whether a character is part of a word.
func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }

// prefixMark stands between a source's short name and a channel's name.
const prefixMark = " | "

// Prefixed puts a source's short name before a channel's name, as in
// "ONE | Harbour News", unless the name starts with it already. A name that
// would be longer than a name can be is cut.
func Prefixed(short, name string) string {
	if short == "" || strings.HasPrefix(strings.ToLower(name), strings.ToLower(short+prefixMark)) {
		return name
	}
	out := short + prefixMark + name
	if utf8.RuneCountInString(out) > maxText {
		out = strings.TrimSpace(string([]rune(out)[:maxText]))
	}
	return out
}

// Start is what several names start with, such as "UK |".
type Start struct {
	Text  string
	Names int // how many start with it
}

// tag finds a short tag at the start of a name: one in brackets, or one
// that a mark ends. A hyphen ends one only with spaces around it, since
// names have hyphens of their own.
var tag = regexp.MustCompile(`^\s*(\[[^\[\]]{1,12}\]|\([^()]{1,12}\)|\|[^|]{1,12}\||[^\s|¦│┃▎•:][^|¦│┃▎•:]{0,11}?\s*[|¦│┃▎•:]|\pL{2,4}\s+[-–—]\s)`)

// Starts returns up to limit tags that at least three of the names, and at
// least one in ten, start with, the most common first, for the settings to
// offer as texts to take out.
func Starts(names []string, limit int) []Start {
	byKey := map[string]*Start{}
	var all []*Start
	for _, name := range names {
		found := strings.Join(strings.Fields(tag.FindString(name)), " ")
		if found == "" || len(strings.TrimSpace(name)) <= len(found) {
			continue
		}
		key := strings.ToLower(strings.ReplaceAll(found, " ", ""))
		s, ok := byKey[key]
		if !ok {
			s = &Start{Text: found}
			byKey[key] = s
			all = append(all, s)
		}
		s.Names++
	}
	var out []Start
	for _, s := range all {
		if s.Names >= 3 && s.Names*10 >= len(names) {
			out = append(out, *s)
		}
	}
	slices.SortStableFunc(out, func(a, b Start) int { return b.Names - a.Names })
	return out[:min(len(out), limit)]
}
