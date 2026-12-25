// SPDX-License-Identifier: AGPL-3.0-or-later

package guide

// What a channel's name says, for the matching of logo packs (D184), which
// keeps rules of its own beside these. Guides are matched with nameParts and
// NameKey alone.

// SplitName returns a channel's name as nameParts reads it: its words, in
// lower case, without a tag at its start or words in brackets, but with the
// quality words at its end; and the country that a tag at its start, or one
// in brackets, names, "" if none.
func SplitName(name string) (words []string, place string) {
	tag, rest := leadingTag(name)
	if place = country(tag); place == "" {
		rest, place = name, bracketedCountry(name)
	}
	return nameWords(rest), place
}

// Country returns the two-letter code of the country that a tag, such as UK
// or USA, names, "" if none.
func Country(tag string) string { return country(tag) }

// CategoryCountry returns the country that a category's name, or a tag at
// its start, names, "" if none.
func CategoryCountry(category string) string { return tagCountry(category) }

// IDCountry returns the country that the end of a guide's ID names, as in
// GraniteNews.uk, "" if none.
func IDCountry(id string) string { return idCountry(id) }

// QualityWord reports whether a word at the end of a channel's name says how
// it is sent, such as hd, rather than what it is.
func QualityWord(word string) bool { return qualityTags[word] }
