// SPDX-License-Identifier: AGPL-3.0-or-later

package rules

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTakingTextsOutOfNames(t *testing.T) {
	for _, c := range []struct {
		what, name, want string
		remove           []string
	}{
		{"a tag", "UK | Harbour News", "Harbour News", []string{"UK |"}},
		{"whatever its case and spaces", "uk|Harbour News", "Harbour News", []string{"UK |"}},
		{"spaces that the text lacks", "UK  |  Harbour News", "Harbour News", []string{"UK|"}},
		{"not the end of a longer word", "MAMLUK | News", "MAMLUK | News", []string{"UK |"}},
		{"not the start of one", "HDTV One", "HDTV One", []string{"HD"}},
		{"not inside one", "Granite FHD", "Granite FHD", []string{"HD"}},
		{"a word at the end", "Harbour News HD", "Harbour News", []string{"HD"}},
		{"a word in the middle", "Harbour HD News", "Harbour News", []string{"hd"}},
		{"the mark that a tag leaves", "UK: Harbour News", "Harbour News", []string{"UK"}},
		{"and one that it leaves at the end", "Harbour News - UK", "Harbour News", []string{"UK"}},
		{"a mark of the name's own", "- Harbour News", "- Harbour News", []string{"UK"}},
		{"a plus sign stays", "UK | +1 Harbour", "+1 Harbour", []string{"UK |"}},
		{"several", "UK | Harbour News (Backup) HD", "Harbour News", []string{"UK |", "(backup)", "HD"}},
		{"in brackets", "[UK] Harbour", "Harbour", []string{"[UK]"}},
		{"a regular expression", "UK 12 Harbour", "Harbour", []string{`/^UK \d+ /`}},
		{"never the whole name", "UK |", "UK |", []string{"UK |"}},
		{"another alphabet", "РУ | Гавань", "Гавань", []string{"ру |"}},
		{"and not the end of its words", "БЕРУ | Гавань", "БЕРУ | Гавань", []string{"РУ |"}},
		{"nothing to take out", "Harbour  News", "Harbour  News", []string{"UK |"}},
	} {
		n, err := CheckNames(Names{Remove: c.remove})
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		take, err := CompileNames(n)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got := take(c.name); got != c.want {
			t.Errorf("%s: %q without %q is %q, want %q", c.what, c.name, c.remove, got, c.want)
		}
	}
}

func TestCheckNames(t *testing.T) {
	got, err := CheckNames(Names{Remove: []string{" UK | ", "", "UK |", "HD"}, Prefix: true})
	if want := (Names{Remove: []string{"UK |", "HD"}, Prefix: true}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("tidied: %+v, %v", got, err)
	}
	many := make([]string, MaxRemove+1)
	for i := range many {
		many[i] = strings.Repeat("x", i+1)
	}
	for what, bad := range map[string][]string{"too many": many, "a bad expression": {"/(/"}, "too long": {strings.Repeat("x", maxPattern+1)},
		"a control character": {"a\x01b"}} {
		if _, err := CheckNames(Names{Remove: bad}); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	if s, err := CheckShortName("  ONE "); s != "ONE" || err != nil {
		t.Errorf("a short name: %q, %v", s, err)
	}
	if _, err := CheckShortName(strings.Repeat("x", MaxShortName+1)); err == nil {
		t.Error("a short name that is too long: accepted")
	}
}

func TestPrefixed(t *testing.T) {
	for _, c := range [][3]string{
		{"ONE", "Harbour News", "ONE | Harbour News"},
		{"ONE", "one | Harbour News", "one | Harbour News"},
		{"", "Harbour News", "Harbour News"},
	} {
		if got := Prefixed(c[0], c[1]); got != c[2] {
			t.Errorf("%q before %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if got := Prefixed("ONE", strings.Repeat("é", 300)); utf8.RuneCountInString(got) != maxText {
		t.Errorf("a long name has %d characters", utf8.RuneCountInString(got))
	}
}

func TestCheckFailover(t *testing.T) {
	f, err := CheckFailover(Failover{Copies: " Exact ", Sources: []int64{2, 1}, Prefer: "fhd"})
	if want := (Failover{Copies: ByWholeName, Sources: []int64{2, 1}, Prefer: "FHD"}); err != nil || !reflect.DeepEqual(f, want) {
		t.Errorf("%+v, %v", f, err)
	}
	if !f.On() {
		t.Error("it is off")
	}
	// One that is off keeps its order.
	for _, copies := range []string{"", "none"} {
		f, err = CheckFailover(Failover{Copies: copies, Sources: []int64{2, 1}})
		if want := (Failover{Copies: NoCopies, Sources: []int64{2, 1}}); err != nil || !reflect.DeepEqual(f, want) || f.On() {
			t.Errorf("off: %+v, %v", f, err)
		}
	}
	for what, bad := range map[string]Failover{"unknown": {Copies: "logo"}, "a source twice": {Copies: ByName, Sources: []int64{1, 1}},
		"no such quality": {Copies: ByName, Prefer: "12K"}} {
		if _, err := CheckFailover(bad); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
}

// By name, quality words do not count; by whole name, they do, wherever
// they stand. A channel an hour later is not a copy.
func TestCopiesByWholeName(t *testing.T) {
	for _, c := range []struct {
		copies, a, b string
		same         bool
	}{
		{ByName, "Harbour News HD", "harbour-news (FHD)", true},
		{ByName, "Harbour News", "Harbour News +1", false},
		{ByName, "Harbour 1", "Harbour +1", false},
		{ByName, "Harbour +1 HD", "Harbour +1", true},
		{ByWholeName, "Harbour News HD", "HARBOUR: News [hd]", true},
		{ByWholeName, "HD Harbour News", "Harbour News HD", true},
		{ByWholeName, "Harbour News HD", "Harbour News FHD", false},
		{ByWholeName, "Harbour News HD", "Harbour News", false},
	} {
		m, err := CompileMerge(Rule{Action: Merge, Copies: c.copies})
		if err != nil {
			t.Fatal(err)
		}
		if a, b := m.Key(Channel{Name: c.a}), m.Key(Channel{Name: c.b}); (a == b) != c.same {
			t.Errorf("%s: %q has the key %q, %q has %q", c.copies, c.a, a, c.b, b)
		}
		if k := m.Key(Channel{Name: "HD 4K"}); k != "" {
			t.Errorf("%s: nothing but qualities has the key %q", c.copies, k)
		}
	}
}

func TestStarts(t *testing.T) {
	names := []string{"UK | One", "UK| Two", "uk |Three", "UK | Four", "[IE] One", "[IE] Two", "[IE] Three",
		"US: One", "US: Two", "FR - Un", "FR - Deux", "FR - Trois", "Harbour News", "Quiet-Sea One", "UK |"}
	want := []Start{{"UK |", 4}, {"[IE]", 3}, {"FR -", 3}}
	if got := Starts(names, 5); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
	if got := Starts(names, 1); len(got) != 1 {
		t.Errorf("limited to 1: %+v", got)
	}
	// Each is a text that can be taken out.
	for _, s := range want {
		take, err := CompileNames(Names{Remove: []string{s.Text}})
		if err != nil {
			t.Fatal(err)
		}
		if got := take(s.Text + " Harbour"); got != "Harbour" {
			t.Errorf("without %q: %q", s.Text, got)
		}
	}
}

func FuzzCompileNames(f *testing.F) {
	f.Add("UK |", "UK | Harbour News")
	f.Add("/^(a|b)/", "abc")
	f.Add("+", "+ + +")
	f.Fuzz(func(t *testing.T, text, name string) {
		n, err := CheckNames(Names{Remove: []string{text}})
		if err != nil || !utf8.ValidString(name) {
			return
		}
		take, err := CompileNames(n)
		if err != nil {
			t.Fatalf("a checked text does not compile: %v", err)
		}
		if got := take(name); got == "" && name != "" {
			t.Errorf("%q without %q is empty", name, text)
		} else if !utf8.ValidString(got) {
			t.Errorf("%q without %q is not text: %q", name, text, got)
		}
	})
}
