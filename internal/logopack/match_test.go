// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"path"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"overscan.gureet.ca/internal/store"
)

// pictures makes a pack's pictures of paths, in order, as read lists them.
func pictures(paths ...string) []Picture {
	var out []Picture
	for i, p := range paths {
		var folders []string
		if dir := path.Dir(p); dir != "." {
			folders = strings.Split(dir, "/")
		}
		out = append(out, Picture{Path: p, Folders: folders, CRC: uint32(i + 1)})
	}
	return out
}

// TestMatch checks which picture of a made-up pack each made-up channel
// takes, and which take none, since a wrong logo is worse than none.
func TestMatch(t *testing.T) {
	x := newIndex(pictures(
		"canada/and-tv-ca.png",
		"canada/granite-news-ca.png",
		"canada/harbour-sports-1-ca.png",
		"canada/maple-kids-ca.png",
		"canada/north-and-south-ca.png",
		"france/canal-granite-plus-fr.png",
		"france/tele-ecole-fr.png",
		"granite.jazz.uk.png",
		"united-kingdom/alt/granite-news-uk.png",
		"united-kingdom/granite-film-new-uk.png",
		"united-kingdom/granite-film-uk.png",
		"united-kingdom/granite-news-alt-uk.png",
		"united-kingdom/granite-news-hd-uk.png",
		"united-kingdom/granite-news-uk.png",
		"united-kingdom/granite-plus-1-uk.png",
		"united-kingdom/harbour-sports-1-uk.png",
		"united-kingdom/regional/granite-weather-uk-hd.png",
		"united-states/granite-me.png",
		"united-states/granite-news.png",
		"world/UK - Quiet Garden.png",
		"world/granite-gold.png",
		"world/quiet-river (Canada).png",
		"world/quiet sea germany.png",
		"world/us-quiet-lake.png",
		"world/1001.png",
	))
	ticked := map[string]bool{"gb": true, "fr": true}
	for _, tt := range []struct {
		name string
		c    store.LogoCandidate
		want string // the picture, "" for none
		how  string
	}{
		{"a tag and a quality word", store.LogoCandidate{Name: "UK: Granite News HD"}, "united-kingdom/granite-news-uk.png", store.LogoByName},
		{"the same name in another country", store.LogoCandidate{Name: "CA | Granite News FHD"}, "canada/granite-news-ca.png", store.LogoByName},
		{"a picture whose folder says its country", store.LogoCandidate{Name: "|US| Granite News"}, "united-states/granite-news.png", store.LogoByName},
		{"a tag in brackets", store.LogoCandidate{Name: "Granite News (CA)"}, "canada/granite-news-ca.png", store.LogoByName},
		{"a country's name in brackets", store.LogoCandidate{Name: "Granite News [Canada]"}, "canada/granite-news-ca.png", store.LogoByName},
		{"a code without a sign", store.LogoCandidate{Name: "Granite News CA HD"}, "canada/granite-news-ca.png", store.LogoByName},
		{"a code before the name", store.LogoCandidate{Name: "CA Granite News"}, "canada/granite-news-ca.png", store.LogoByName},
		{"raised letters", store.LogoCandidate{Name: "UK: Granite News ᴴᴰ"}, "united-kingdom/granite-news-uk.png", store.LogoByName},
		{"a category's tag", store.LogoCandidate{Name: "Harbour Sports 1", Category: "CA| Sports"}, "canada/harbour-sports-1-ca.png", store.LogoByName},
		{"a category's first word", store.LogoCandidate{Name: "Harbour Sports 1", Category: "Canada Sports"}, "canada/harbour-sports-1-ca.png", store.LogoByName},
		{"the country of its guide's ID", store.LogoCandidate{Name: "Harbour Sports 1", XMLTVID: "HarbourSports1.ca"}, "canada/harbour-sports-1-ca.png", store.LogoByName},
		{"its guide's ID", store.LogoCandidate{Name: "Something else", XMLTVID: "Granite.Jazz.uk"}, "granite.jazz.uk.png", store.LogoByID},
		{"its guide's ID with a feed", store.LogoCandidate{Name: "Something else", XMLTVID: "granite.jazz.uk@HD"}, "granite.jazz.uk.png", store.LogoByID},
		{"the ID of the guide that fills it", store.LogoCandidate{Name: "Something else", GuideID: "granite.jazz.uk"}, "granite.jazz.uk.png", store.LogoByID},
		{"a number for an ID", store.LogoCandidate{Name: "Something else", XMLTVID: "1001"}, "", ""},
		{"the name in its guide", store.LogoCandidate{Name: "CA: GNC", GuideID: "gnc", GuideNames: []string{"GNC", "Granite News"}}, "canada/granite-news-ca.png", store.LogoByName},
		{"a name of another country in its guide", store.LogoCandidate{Name: "DE: GNC", GuideID: "gnc", GuideNames: []string{"UK: Granite News"}}, "", ""},
		{"and at the start", store.LogoCandidate{Name: "CA TV"}, "", ""},
		{"and and &", store.LogoCandidate{Name: "CA: North & South"}, "canada/north-and-south-ca.png", store.LogoByName},
		{"plus and +", store.LogoCandidate{Name: "FR: Canal Granite+ HD"}, "france/canal-granite-plus-fr.png", store.LogoByName},
		{"an hour later", store.LogoCandidate{Name: "UK: Granite +1"}, "united-kingdom/granite-plus-1-uk.png", store.LogoByName},
		{"not an hour later", store.LogoCandidate{Name: "UK: Granite News +1"}, "", ""},
		{"accents", store.LogoCandidate{Name: "FR: Télé École"}, "france/tele-ecole-fr.png", store.LogoByName},
		{"a version's word that is in the name", store.LogoCandidate{Name: "UK: Granite Film New"}, "united-kingdom/granite-film-new-uk.png", store.LogoByName},
		{"the plain version", store.LogoCandidate{Name: "UK: Granite Film"}, "united-kingdom/granite-film-uk.png", store.LogoByName},
		{"a deeper folder, and a quality after the country", store.LogoCandidate{Name: "UK: Granite Weather"}, "united-kingdom/regional/granite-weather-uk-hd.png", store.LogoByName},
		{"a picture's tag", store.LogoCandidate{Name: "UK: Quiet Garden"}, "world/UK - Quiet Garden.png", store.LogoByName},
		{"a picture's country in brackets", store.LogoCandidate{Name: "CA: Quiet River"}, "world/quiet-river (Canada).png", store.LogoByName},
		{"a picture's country by its name", store.LogoCandidate{Name: "DE: Quiet Sea"}, "world/quiet sea germany.png", store.LogoByName},
		{"a picture's code before its name", store.LogoCandidate{Name: "US: Quiet Lake"}, "world/us-quiet-lake.png", store.LogoByName},
		{"a name that ends in a code", store.LogoCandidate{Name: "US: Granite Me"}, "united-states/granite-me.png", store.LogoByName},
		{"a picture without a country, among many with one", store.LogoCandidate{Name: "UK: Granite Gold"}, "", ""},
		{"a whole country's name that is not its own", store.LogoCandidate{Name: "Granite News Canada"}, "", ""},
		{"a whole country's name that is its own", store.LogoCandidate{Name: "CA: Granite News Canada"}, "canada/granite-news-ca.png", store.LogoByName},

		{"a name alone, in one country ticked", store.LogoCandidate{Name: "Granite News HD"}, "united-kingdom/granite-news-uk.png", store.LogoByNameAlone},
		{"a name alone, in a country not ticked", store.LogoCandidate{Name: "Maple Kids"}, "", ""},
		{"a name alone, without a country anywhere", store.LogoCandidate{Name: "Granite Gold"}, "world/granite-gold.png", store.LogoByNameAlone},
		{"a country that the pack has not", store.LogoCandidate{Name: "DE: Granite News"}, "", ""},
		{"a longer name", store.LogoCandidate{Name: "UK: Granite News Extra"}, "", ""},
		{"a shorter name", store.LogoCandidate{Name: "UK: Granite"}, "", ""},
		{"a category that starts with a word that is a code", store.LogoCandidate{Name: "Granite News", Category: "My channels"}, "united-kingdom/granite-news-uk.png", store.LogoByNameAlone},
		{"nothing but signs", store.LogoCandidate{Name: "UK: ***"}, "", ""},
	} {
		i, how := x.match(readChannel(tt.c), ticked)
		got := ""
		if how != "" {
			got = x.pictures[i].Path
		}
		if got != tt.want || how != tt.how {
			t.Errorf("%s: %q took %q (%q), want %q (%q)", tt.name, tt.c.Name, got, how, tt.want, tt.how)
		}
	}
	// In a pack that says nothing of countries, a name is enough.
	plain := newIndex(pictures("granite news.png", "harbour-sports-1.png", "maple-kids-ca.png"))
	for name, want := range map[string]string{"UK: Granite News HD": "granite news.png", "Harbour Sports 1": "harbour-sports-1.png",
		"UK: Maple Kids": "", "CA: Maple Kids": "maple-kids-ca.png", "UK: Granite": ""} {
		i, how := plain.match(readChannel(store.LogoCandidate{Name: name}), nil)
		if got := plain.pictures[i].Path; how != "" && got != want || how == "" && want != "" {
			t.Errorf("a pack without countries: %s took %s (%s), want %q", name, got, how, want)
		}
	}
	// A name in two countries that are ticked says nothing.
	if _, how := x.match(readChannel(store.LogoCandidate{Name: "Granite News"}), map[string]bool{"gb": true, "ca": true}); how != "" {
		t.Errorf("a name in two countries ticked matched: %s", how)
	}
	c := readChannel(store.LogoCandidate{Name: "Granite News"})
	if got := x.fits(c, map[string]bool{"gb": true}); !reflect.DeepEqual(got, []string{"ca", "us"}) {
		t.Errorf("a name alone fits %v", got)
	}
	if got := x.fits(readChannel(store.LogoCandidate{Name: "DE: Granite News"}), nil); got != nil {
		t.Errorf("a channel with a country fits %v", got)
	}
}

func TestPlaces(t *testing.T) {
	got := Places(pictures("a-uk.png", "b-uk-hd.png", "c-alt-uk.png", "France/d.png", "France/e-de.png", "f.png", "us-g.png", "in-focus.png", "United Kingdom/x/h.png"))
	if want := map[string]int{"gb": 4, "fr": 1, "de": 1, "us": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("places %v, want %v", got, want)
	}
}

// TestCountries checks that every country that a tag can name has a name,
// and that each name is that of one country.
func TestCountries(t *testing.T) {
	seen := map[string]string{}
	for a := 'a'; a <= 'z'; a++ {
		for b := 'a'; b <= 'z'; b++ {
			code := string([]rune{a, b})
			if !ValidCountry(code) {
				if _, ok := countryNames[code]; ok {
					t.Errorf("%s has a name, but no tag names it", code)
				}
				continue
			}
			name, ok := countryNames[code]
			if !ok {
				t.Errorf("%s has no name", code)
			}
			if other, ok := seen[name]; ok {
				t.Errorf("%s and %s are both %s", other, code, name)
			}
			seen[name] = code
			if got := placeNamed(name); got != code {
				t.Errorf("%s is %s, not %s", name, got, code)
			}
		}
	}
	for text, want := range map[string]string{"united-kingdom": "gb", "UK": "gb", "USA": "us", "Türkiye": "tr", "cote d'ivoire": "ci",
		"sports": "", "": "", "tv": ""} {
		if got := placeNamed(text); got != want {
			t.Errorf("%q names %q, want %q", text, got, want)
		}
	}
	if CountryName("gb") != "United Kingdom" || CountryName("xx") != "XX" {
		t.Error("the countries' names")
	}
}

// FuzzMatch checks that a channel named as a picture is, with its country as
// a tag, takes a picture, and that no name fails.
func FuzzMatch(f *testing.F) {
	for _, s := range []string{"granite-news", "Granite News HD", "UK: Granite", "a and b +1", "& TV", "new", "ᴴᴰ", "é (Canada)", "in", "["} {
		f.Add(s, s, s)
	}
	f.Fuzz(func(t *testing.T, name, category, id string) {
		if strings.ContainsAny(name, "/\x00") || len(name) > 200 || !utf8.ValidString(name) {
			return
		}
		pics := pictures("uk/" + name + ".png")
		x := newIndex(pics)
		c := store.LogoCandidate{Name: name, Category: category, XMLTVID: id, GuideNames: []string{name, category}}
		_, _ = x.match(readChannel(c), map[string]bool{"gb": true})
		x.fits(readChannel(c), nil)
		words, place := nameWords(name)
		words = withoutQuality(words)
		if k := key(words); k == "" || place != "" || variants[words[len(words)-1]] || lastPlace(words[len(words)-1]) != "" || strings.HasPrefix(path.Ext(name), ".") {
			return
		}
		if _, how := x.match(readChannel(store.LogoCandidate{Name: "UK: " + strings.Join(words, " ")}), nil); how == "" {
			t.Errorf("UK: %s did not take %s", strings.Join(words, " "), pics[0].Path)
		}
	})
}
