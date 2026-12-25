// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"path"
	"strings"

	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/store"
)

// What pictures' and channels' names say (D184). Both are read as words, in
// lower case and without accents, and compared as those words run together,
// so that "Granite News HD" and granite-news-uk.png are one name once the
// quality and the country are taken off. The rules are the packs' own: the
// guides' (guide.NameKey) stay as they are, so that no channel's guide
// changes with them.

// moreQuality are words that say how a channel is sent, beside those that
// guides leave out (guide.QualityWord).
var moreQuality = map[string]bool{"hd+": true, "fullhd": true, "hdr": true, "hdr10": true, "2160p": true}

func quality(word string) bool { return guide.QualityWord(word) || moreQuality[word] }

// variants are the words at the end of a picture's name that say that it is
// another version of a logo: another shape, colour or age.
var variants = map[string]bool{"alt": true, "alternate": true, "alternative": true, "hz": true, "horizontal": true, "vertical": true,
	"square": true, "wide": true, "custom": true, "icon": true, "logo": true, "white": true, "black": true, "color": true, "colour": true,
	"mono": true, "light": true, "dark": true, "transparent": true, "old": true, "new": true, "bug": true}

// notPlaces are the codes of countries that are also words with which a
// name can start, such as "My channels". Before a colon or a bar, as in
// "IN: News", they count all the same.
var notPlaces = map[string]bool{"in": true, "no": true, "my": true, "at": true, "is": true, "it": true, "be": true, "me": true,
	"so": true, "to": true, "am": true, "as": true, "do": true, "la": true, "al": true, "id": true, "ad": true, "st": true}

// form is a way to read a name: its words run together, and the country
// that goes with them, "" for none.
type form struct{ key, place string }

// key runs words together, with "and" between two left out, as "&" is, and
// "plus" written as "+".
func key(words []string) string {
	var b strings.Builder
	for i, w := range words {
		switch {
		case w == "and" && i > 0 && i < len(words)-1:
		case w == "plus":
			b.WriteByte('+')
		default:
			b.WriteString(w)
		}
	}
	return b.String()
}

// withoutQuality takes the quality words off the end of a name, but for its
// first word.
func withoutQuality(words []string) []string {
	for len(words) > 1 && quality(words[len(words)-1]) {
		words = words[:len(words)-1]
	}
	return words
}

// pictureForm is a form of a picture's name, and how much the picture is
// preferred to others of the same form: the lower the more.
type pictureForm struct {
	form
	rank int
}

// The parts of a pictureForm's rank, the heaviest first: another version of
// the logo; a word that may be a country's code kept as part of the name; a
// quality word; and how deep in folders the picture is.
const (
	rankVariant = 1 << 12
	rankWhole   = 1 << 11
	rankQuality = 1 << 10
	rankDepth   = rankQuality - 1
)

// pictureReading is what a picture's name says.
type pictureReading struct {
	id    string // the name itself, in lower case, for a guide's ID
	place string // the country that it shows, "" for none
	forms []pictureForm
}

// readPicture reads a picture's name. Its country is a tag at its start or
// in brackets, as in "UK - Granite News.png", or a code or a name at its
// end, as in granite-news-uk.png, or a code at its start, or else that of
// the nearest folder named after a country.
func readPicture(p Picture) pictureReading {
	stem := strings.TrimSuffix(path.Base(p.Path), path.Ext(p.Path))
	out := pictureReading{id: strings.ToLower(strings.TrimSpace(stem))}
	folder := ""
	for i := len(p.Folders) - 1; i >= 0 && folder == ""; i-- {
		folder = placeNamed(p.Folders[i])
	}
	rank := min(strings.Count(p.Path, "/"), rankDepth)
	add := func(words []string, place string, rank int) {
		if k := key(words); k != "" {
			out.forms = append(out.forms, pictureForm{form{k, first(place, folder)}, rank})
		}
	}
	words, tag := nameWords(stem)
	whole := withoutQuality(words)
	place := tag
	for more := true; more && len(words) > 1; {
		last := words[len(words)-1]
		c := lastPlace(last)
		switch {
		case quality(last):
			rank |= rankQuality
		case variants[last]:
			// It may be part of the name: granite-new-uk.png can be the
			// logo of a channel named Granite New.
			add(withoutQuality(words), place, rank|rankWhole)
			rank |= rankVariant
		case place == "" && c != "":
			place = c
		default:
			more = false
			continue
		}
		words = words[:len(words)-1]
	}
	out.place = first(place, folder)
	add(words, place, rank)
	if place == "" && len(words) > 1 {
		if c := guide.Country(words[0]); c != "" {
			add(words[1:], c, rank)
			if folder == "" && !notPlaces[words[0]] {
				out.place = c
			}
		}
	}
	if place != tag && place != folder {
		// What reads as a country may be a word of the name.
		add(whole, "", rank|rankWhole)
	}
	return out
}

// lastPlace returns the country that the last word of a name is the code or
// the name of, "" for none.
func lastPlace(word string) string {
	if c := guide.Country(word); c != "" {
		return c
	}
	return countryCodes[word]
}

func first(texts ...string) string {
	for _, t := range texts {
		if t != "" {
			return t
		}
	}
	return ""
}

// nameWords returns the words of a name, without a country's tag at its
// start and what is in brackets, and the country that either names.
func nameWords(name string) ([]string, string) {
	name = store.Fold(name)
	words, place := guide.SplitName(name)
	if place == "" {
		place = bracketed(name)
	}
	return words, place
}

// bracketed returns the country whose name is in brackets in a name, as in
// "Granite News (Canada)", "" if none is.
func bracketed(name string) string {
	for {
		i := strings.IndexAny(name, "([")
		if i < 0 {
			return ""
		}
		name = name[i+1:]
		j := strings.IndexAny(name, ")]")
		if j < 0 {
			return ""
		}
		if place := placeNamed(name[:j]); place != "" {
			return place
		}
		name = name[j+1:]
	}
}

// categoryPlace returns the country that a category's name shows: by its
// tag or as its whole name, as guides read it, or by its first words, as
// "UK Sports" and "Canada | News" do; "" for none.
func categoryPlace(category string) string {
	if c := guide.CategoryCountry(category); c != "" {
		return c
	}
	words := strings.FieldsFunc(store.Fold(category), func(r rune) bool { return (r < 'a' || r > 'z') && r < 0x80 })
	for n := min(len(words), 4); n > 0; n-- {
		if c := countryCodes[placeKey(strings.Join(words[:n], ""))]; c != "" {
			return c
		}
	}
	if len(words) > 0 && !notPlaces[words[0]] {
		return guide.Country(words[0])
	}
	return ""
}
