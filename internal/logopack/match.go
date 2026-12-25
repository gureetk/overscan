// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"strings"
	"unicode"

	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/store"
)

// Matching a pack's pictures with channels (D184). A channel takes the
// picture named after its guide ID; else the one with its name and its
// country; else, if it shows no country, the one with its name alone, if
// the picture shows none either, or is of a country that the administrator
// ticked for the pack. In a pack whose pictures mostly show no country, one
// that shows none is of any channel of its name. Nothing looser counts,
// since a wrong logo is worse than none.

// index is a pack's pictures by their names.
type index struct {
	pictures []Picture
	ids      map[string]int32
	names    map[string][]named
	// placeless says that most of the pictures show no country, so that a
	// picture without one says nothing against a channel's.
	placeless bool
}

// named is a picture of a name: its country, "" for none, and its rank
// among those of that name and country, the lowest of which is the one.
type named struct {
	place   string
	rank    int
	picture int32
}

func newIndex(pictures []Picture) *index {
	x := &index{pictures: pictures, ids: make(map[string]int32, len(pictures)), names: make(map[string][]named, len(pictures))}
	placed := 0
	for i, p := range pictures {
		r := readPicture(p)
		if r.place != "" {
			placed++
		}
		if _, ok := x.ids[r.id]; !ok && r.id != "" {
			x.ids[r.id] = int32(i)
		}
		for _, f := range r.forms {
			x.add(f, int32(i))
		}
	}
	x.placeless = placed*2 < len(pictures)
	return x
}

// add keeps the best picture of a form: the lowest rank, and of those the
// first by path.
func (x *index) add(f pictureForm, picture int32) {
	all := x.names[f.key]
	for i := range all {
		if all[i].place == f.place {
			if f.rank < all[i].rank {
				all[i].rank, all[i].picture = f.rank, picture
			}
			return
		}
	}
	x.names[f.key] = append(all, named{f.place, f.rank, picture})
}

// Places counts pictures by the country that they show, leaving out those
// that show none.
func Places(pictures []Picture) map[string]int {
	out := map[string]int{}
	for _, p := range pictures {
		if place := readPicture(p).place; place != "" {
			out[place]++
		}
	}
	return out
}

func (x *index) find(f form) (int32, bool) {
	if f.key == "" {
		return 0, false
	}
	for _, n := range x.names[f.key] {
		if n.place == f.place {
			return n.picture, true
		}
	}
	return 0, false
}

// channel is what a channel is matched by.
type channel struct {
	id    int64
	ids   []string // its guide's IDs, in lower case
	place string   // the country that it shows, "" for none
	// placed are the forms of its names with a country, and names the names
	// alone; the first that a picture has wins, placed before names.
	placed []form
	names  []string
}

// readChannel reads a channel's names. Its country is the one that its name
// shows, or else its category, or else its guide's ID.
func readChannel(c store.LogoCandidate) channel {
	out := channel{id: c.ID}
	for _, id := range []string{c.XMLTVID, c.GuideID} {
		id = strings.ToLower(strings.TrimSpace(id))
		// A number alone, which many lists count their channels with, says
		// nothing of a picture named after a number.
		if strings.IndexFunc(id, unicode.IsLetter) < 0 {
			continue
		}
		out.ids = append(out.ids, id)
		if short, _, ok := strings.Cut(id, "@"); ok && short != "" { // GraniteNews.uk@HD
			out.ids = append(out.ids, short)
		}
	}
	words, own := nameWords(c.Name)
	words = withoutQuality(words)
	place := first(own, categoryPlace(c.Category), guide.IDCountry(c.XMLTVID), guide.IDCountry(c.GuideID))
	out.place = place
	names := []string{key(words)}
	add := func(words []string, place string) {
		if f := (form{key(words), place}); f.key != "" {
			out.placed = append(out.placed, f)
		}
	}
	if place != "" {
		add(words, place)
	}
	if len(words) > 1 {
		// A country without a sign that marks it as a tag, as in "Granite
		// News UK" and "UK Granite News". A country's whole name can be part
		// of a channel's in another, so it counts only if it is the
		// channel's.
		end := len(words) - 1
		if c := lastPlace(words[end]); c != "" && (place == c || place == "" && guide.Country(words[end]) != "") {
			add(withoutQuality(words[:end]), c)
		}
		if c := guide.Country(words[0]); c != "" && (place == "" || place == c) {
			add(words[1:], c)
		}
	}
	for _, n := range c.GuideNames {
		words, own := nameWords(n)
		words = withoutQuality(words)
		if own != "" && place != "" && own != place {
			continue
		}
		if at := first(place, own); at != "" {
			add(words, at)
		}
		names = append(names, key(words))
	}
	for _, n := range names {
		if n != "" {
			out.names = append(out.names, n)
		}
	}
	return out
}

// match returns the picture of a channel in the pack, and how it was found;
// "" for none. ticked are the countries in which its name alone counts.
func (x *index) match(c channel, ticked map[string]bool) (int32, string) {
	for _, id := range c.ids {
		if i, ok := x.ids[id]; ok {
			return i, store.LogoByID
		}
	}
	for _, f := range c.placed {
		if i, ok := x.find(f); ok {
			return i, store.LogoByName
		}
	}
	if c.place != "" && !x.placeless {
		return 0, ""
	}
	for _, name := range c.names {
		// A name in several of the countries ticked stays without a logo:
		// nothing says which it is.
		found, n := int32(0), 0
		for _, m := range x.names[name] {
			if c.place == "" && m.place != "" && ticked[m.place] {
				found = m.picture
				n++
			}
		}
		if n == 1 {
			return found, store.LogoByNameAlone
		}
		if n > 1 {
			return 0, ""
		}
	}
	for _, name := range c.names {
		if i, ok := x.find(form{name, ""}); ok {
			return i, store.LogoByNameAlone
		}
	}
	return 0, ""
}

// fits returns the countries, of those not ticked for the pack, in which it
// has a picture of the name of a channel that shows no country and that the
// pack has no logo for.
func (x *index) fits(c channel, ticked map[string]bool) []string {
	if c.place != "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, name := range c.names {
		for _, m := range x.names[name] {
			if m.place != "" && !ticked[m.place] && !seen[m.place] {
				seen[m.place] = true
				out = append(out, m.place)
			}
		}
	}
	return out
}
