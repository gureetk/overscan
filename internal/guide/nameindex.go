// SPDX-License-Identifier: AGPL-3.0-or-later

package guide

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Names that are close to a channel's (D140): what the suggestions of a
// guide for a channel, and of a logo in a pack (D179), come from. They are
// only offered, never applied.

const (
	// commonWord is the share of the names that a word must be in for a
	// suggestion not to start from it, unless the channel has no other.
	commonWord = 0.05
	// closeEnough is the least likeness, from 0 to 1, that is suggested.
	closeEnough = 0.6
)

// NameIndex holds the words of the names of many things, by their places,
// from 0, in the order in which they were added, to find those whose names
// are close to a channel's.
type NameIndex struct {
	words   [][][]int32        // per thing, per name: its words
	joined  [][]string         // the same, each run together
	keys    map[string][]int32 // per name's words run together: the things
	byWord  map[int32][]int32  // per word: the things that have it
	vocab   map[string]int32
	text    []string // per word: the word
	df      []int32  // per word: how many things have it
	country []string
}

// NewNameIndex returns an index with room for n things.
func NewNameIndex(n int) *NameIndex {
	return &NameIndex{words: make([][][]int32, 0, n), joined: make([][]string, 0, n), keys: map[string][]int32{},
		byWord: map[int32][]int32{}, vocab: map[string]int32{}, country: make([]string, 0, n)}
}

// Add adds a thing by its names, and the country that it is of; "" for the
// one that its names show, if any.
func (x *NameIndex) Add(names []string, place string) {
	i := len(x.words)
	x.words, x.joined, x.country = append(x.words, nil), append(x.joined, nil), append(x.country, place)
	for _, name := range names {
		words, shown := likenessWords(name)
		if x.country[i] == "" {
			x.country[i] = shown
		}
		x.add(i, words)
	}
}

// add adds a name of thing i, by its words.
func (x *NameIndex) add(i int, words []string) {
	if len(words) == 0 {
		return
	}
	ids := make([]int32, len(words))
	for j, w := range words {
		id, ok := x.vocab[w]
		if !ok {
			id = int32(len(x.df))
			x.vocab[w] = id
			x.df = append(x.df, 0)
			x.text = append(x.text, w)
		}
		ids[j] = id
		if in := x.byWord[id]; len(in) == 0 || in[len(in)-1] != int32(i) {
			x.df[id]++
			x.byWord[id] = append(in, int32(i))
		}
	}
	x.words[i] = append(x.words[i], ids)
	key := strings.Join(words, "")
	x.joined[i] = append(x.joined[i], key)
	if ks := x.keys[key]; len(ks) == 0 || ks[len(ks)-1] != int32(i) {
		x.keys[key] = append(ks, int32(i))
	}
}

// numberWords are spelt numbers, which names write either way.
var numberWords = map[string]string{"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6",
	"seven": "7", "eight": "8", "nine": "9", "ten": "10", "eleven": "11", "twelve": "12"}

// likenessWords returns the words that a name is compared by for
// suggestions, and the country that it names, if any: as nameParts reads
// it, with quality words left out wherever they are, numbers written as
// digits, and a country's code at its end taken as its country.
func likenessWords(name string) (words []string, place string) {
	tag, rest := leadingTag(name)
	if place = country(tag); place == "" {
		rest = name
		place = bracketedCountry(name)
	}
	for _, word := range nameWords(rest) {
		if qualityTags[word] {
			continue
		}
		for _, w := range splitDigits(word) {
			if d, ok := numberWords[w]; ok {
				w = d
			}
			words = append(words, w)
		}
	}
	if n := len(words); n > 1 {
		if c := country(words[n-1]); c != "" && len(words[n-1]) <= 3 {
			if place == "" {
				place = c
			}
			words = words[:n-1]
		}
	}
	return words, place
}

// splitDigits splits a word where letters meet digits, as in "bbc1".
func splitDigits(word string) []string {
	var out []string
	start := 0
	var last rune
	for i, r := range word {
		if i > 0 && (unicode.IsDigit(r) && unicode.IsLetter(last) || unicode.IsLetter(r) && unicode.IsDigit(last)) {
			out = append(out, word[start:i])
			start = i
		}
		last = r
	}
	return append(out, word[start:])
}

// idWords returns the words of a guide ID, split at its dots, dashes,
// underscores, changes of case and between letters and digits, without
// what follows an "@", a country's code at its end and the parts of a
// domain: "GraniteNews.uk" gives "granite" and "news", and
// "channel4.co.uk" "channel" and "4".
func idWords(id string) []string {
	id, _, _ = strings.Cut(id, "@")
	if i := strings.LastIndexByte(id, '.'); i > 0 && country(id[i+1:]) != "" {
		id = id[:i]
	}
	var b strings.Builder
	var last rune
	for _, r := range id {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			b.WriteRune(' ')
		case unicode.IsUpper(r) && unicode.IsLower(last), unicode.IsDigit(r) && unicode.IsLetter(last),
			unicode.IsLetter(r) && unicode.IsDigit(last):
			b.WriteRune(' ')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
		last = r
	}
	words, _ := likenessWords(b.String())
	return slices.DeleteFunc(words, func(w string) bool { return domainWords[w] })
}

// domainWords are parts of the domains that guide IDs are often written
// as, which are no part of a channel's name.
var domainWords = map[string]bool{"co": true, "com": true, "net": true, "org": true, "example": true}

// weight is how much sharing a word says, by how few things have it. A
// number says little, however rare: channels that differ by a number
// share the rest of their names.
func (x *NameIndex) weight(id int32, known bool) float64 {
	df := 0.0
	if known {
		df = float64(x.df[id])
	}
	w := math.Log(1 + float64(len(x.words)+1)/(df+1))
	if known && isNumber(x.text[id]) {
		w = min(w, 1)
	}
	return w
}

// isNumber reports whether a word is all digits.
func isNumber(w string) bool {
	return w != "" && strings.IndexFunc(w, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

// likeness compares a channel's words with an option's. One name's words
// must all be in the other's, spelt the same or a little differently, as
// "harbor" is from "harbour"; else they are not alike at all, since two
// channels of one family share most of their names ("Granite News" and
// "Granite Sport"). How alike they are is then twice the weight of the
// words that they share over the weight of both, so that sharing a rare
// word counts for more than sharing "news", and a word spelt differently
// counts for most of its weight. Names with numbers, none of them the
// same, are other channels: they count half. Where their words run
// together are the same, suggest takes them as alike as can be.
func (x *NameIndex) likeness(words []string, ids []int32, known []bool, option []int32) float64 {
	var shared, ours, theirs float64
	have := make(map[int32]bool, len(option))
	for _, id := range option {
		if !have[id] {
			have[id] = true
			theirs += x.weight(id, true)
		}
	}
	found := map[int32]bool{} // their words that ours have
	seen := map[string]bool{}
	missing := 0 // our words that theirs lack
	ourNumbers, sharedNumbers := false, false
	for i, w := range words {
		if seen[w] {
			continue
		}
		seen[w] = true
		wt := x.weight(ids[i], known[i])
		if isNumber(w) {
			wt = min(wt, 1)
			ourNumbers = true
			sharedNumbers = sharedNumbers || known[i] && have[ids[i]]
		}
		ours += wt
		if known[i] && have[ids[i]] {
			shared += wt
			found[ids[i]] = true
			continue
		}
		alike := false
		for id := range have {
			if spelt(w, x.text[id]) {
				shared += 0.8 * min(wt, x.weight(id, true))
				found[id] = true
				alike = true
				break
			}
		}
		if !alike {
			missing++
		}
	}
	if ours+theirs == 0 || missing > 0 && len(found) < len(have) {
		return 0
	}
	score := 2 * shared / (ours + theirs)
	if ourNumbers && !sharedNumbers {
		for id := range have {
			if isNumber(x.text[id]) {
				return score / 2
			}
		}
	}
	return score
}

// spelt reports whether two words of letters are the same word spelt a
// little differently: one letter added, left out or changed in words of
// five letters or more, or two in words of nine or more.
func spelt(a, b string) bool {
	if a == b || len(a) < 5 || len(b) < 5 {
		return false
	}
	allowed := 1
	if len(a) >= 9 && len(b) >= 9 {
		allowed = 2
	}
	if d := len(a) - len(b); d > allowed || -d > allowed {
		return false
	}
	for _, r := range a + b {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	// Levenshtein's distance, row by row, stopping once it is too far.
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		least := cur[0]
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			least = min(least, cur[j])
		}
		if least > allowed {
			return false
		}
		prev, cur = cur, prev
	}
	return prev[len(b)] <= allowed
}

// Close returns the things whose names are close to one of a channel's, the
// closest first, at most limit of them, but for those that skip, unless nil,
// is true of. place is the country that the channel shows, "" for none: a
// thing of another counts for less.
func (x *NameIndex) Close(names []string, place string, limit int, skip func(i int) bool) []int {
	best := map[int32]float64{}
	for _, name := range names {
		words, _ := likenessWords(name)
		x.close(words, best)
	}
	type suggestion struct {
		thing int32
		score float64
	}
	var out []suggestion
	for o, score := range best {
		if skip != nil && skip(int(o)) {
			continue
		}
		switch theirs := x.country[o]; {
		case place != "" && theirs != "" && theirs != place:
			score *= 0.5
		case place != "" && theirs == place:
			score = min(1, score+0.1)
		}
		if score >= closeEnough {
			out = append(out, suggestion{o, score})
		}
	}
	slices.SortFunc(out, func(a, b suggestion) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.thing, b.thing)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	things := make([]int, len(out))
	for i, s := range out {
		things[i] = int(s.thing)
	}
	return things
}

// close scores the things that a name can be close to, keeping in best the
// best score of each.
func (x *NameIndex) close(words []string, best map[int32]float64) {
	ids := make([]int32, len(words))
	known := make([]bool, len(words))
	for i, w := range words {
		ids[i], known[i] = x.vocab[w]
	}
	// Those that share a word with it, leaving out words that many have
	// unless it has no other, and those whose words run together are its
	// own.
	found := map[int32]bool{}
	rare := false
	common := commonWord * float64(len(x.words))
	for i := range words {
		if known[i] && float64(x.df[ids[i]]) <= common {
			rare = true
		}
	}
	for i := range words {
		if !known[i] || rare && float64(x.df[ids[i]]) > common {
			continue
		}
		for _, o := range x.byWord[ids[i]] {
			found[o] = true
		}
	}
	key := strings.Join(words, "")
	for _, o := range x.keys[key] {
		found[o] = true
	}
	for o := range found {
		for j, name := range x.words[o] {
			score := x.likeness(words, ids, known, name)
			if key != "" && x.joined[o][j] == key {
				score = 1
			}
			best[o] = max(best[o], score)
		}
	}
}
