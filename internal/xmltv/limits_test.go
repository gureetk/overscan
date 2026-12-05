// SPDX-License-Identifier: AGPL-3.0-or-later

package xmltv

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/memtest"
)

// parseAll parses input with handlers that count what they get.
func parseAll(input string) (channels, programmes int, err error) {
	r, err := Open(strings.NewReader(input))
	if err != nil {
		return 0, 0, err
	}
	_, err = Parse(r, Handler{
		Channel:   func(Channel) error { channels++; return nil },
		Programme: func(Programme) error { programmes++; return nil },
	})
	return channels, programmes, err
}

const programmeHead = `<programme start="20261205180000" stop="20261205190000" channel="one">`

// Each kind of token is held to MaxTokenLen while it is read, whatever it
// is and wherever it is: a token is built whole before the parser sees it.
func TestTokensPastTheLimit(t *testing.T) {
	long := strings.Repeat("a", MaxTokenLen)
	lts := strings.Repeat("<a", MaxTokenLen/2) // a run with '<' all through it
	for name, input := range map[string]string{
		"description":       `<tv>` + programmeHead + `<title>News</title><desc>` + long + `</desc></programme></tv>`,
		"text between":      `<tv>` + long + `<channel id="one"/></tv>`,
		"text in a skipped": `<tv>` + programmeHead + `<title>News</title><credits><actor>` + long + `</actor></credits></programme></tv>`,
		"attribute":         `<tv><channel id="` + long + `"/></tv>`,
		"element's name":    `<tv><` + long + `/></tv>`,
		"comment":           `<tv><!--` + lts + `--></tv>`,
		"CDATA":             `<tv>` + programmeHead + `<title>News</title><desc><![CDATA[` + lts + `]]></desc></programme></tv>`,
		"instruction":       `<tv><?x ` + lts + `?></tv>`,
		"directive":         `<tv><!DOCTYPE tv [` + strings.Repeat("<!ENTITY a 'b'>", MaxTokenLen/15) + `]></tv>`,
	} {
		_, _, err := parseAll(input)
		if !errors.Is(err, errTokenTooLong) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The same in ISO-8859-1, which is read through buffers of a few KiB
	// that the count passes over.
	latin := `<?xml version="1.0" encoding="ISO-8859-1"?><tv>` + programmeHead + `<title>News</title><desc>` +
		strings.Repeat("\xe9", MaxTokenLen+16<<10) + `</desc></programme></tv>`
	if _, _, err := parseAll(latin); !errors.Is(err, errTokenTooLong) {
		t.Errorf("ISO-8859-1: %v", err)
	}
	// Before the guide's tv element too, a token past the limit is told as
	// it is.
	if _, _, err := parseAll(`<!--` + lts + `--><tv></tv>`); !errors.Is(err, errTokenTooLong) {
		t.Errorf("before tv: %v", err)
	}
}

// Text just within the limit is read, and cut as ever.
func TestTokensWithinTheLimit(t *testing.T) {
	desc := strings.Repeat("word ", (MaxTokenLen-1024)/5)
	input := `<?xml version="1.0"?><tv><channel id="one"><display-name>One</display-name></channel>` + programmeHead +
		`<title>News</title><desc>` + desc + `</desc><category>` + desc + `</category></programme>` +
		programmeHead + `<title>More</title></programme></tv>`
	r, _ := Open(strings.NewReader(input))
	var got []Programme
	if _, err := Parse(r, Handler{Programme: func(p Programme) error { got = append(got, p); return nil }}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got[0].Desc) != MaxDescLen-1 || !strings.HasPrefix(got[0].Desc, "word word") ||
		len(got[0].Category) > MaxNameLen || got[1].Title != "More" {
		t.Errorf("%d programmes; the first's description has %d bytes", len(got), len(got[0].Desc))
	}
}

// Elements open at once are held to maxDepth, at the guide's top as inside
// a programme, and an element to maxAttrs attributes.
func TestDepthAndAttributes(t *testing.T) {
	nest := func(n int) string { return strings.Repeat("<x>", n) + strings.Repeat("</x>", n) }
	name := func(n int) string { return strings.Repeat("n", n) }
	attrs := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, ` xmlns:p%d="urn:example:%d"`, i, i)
		}
		return b.String()
	}
	for name, c := range map[string]struct {
		input string
		want  error
	}{
		"deep at the top":        {`<tv>` + nest(maxDepth-1) + `</tv>`, nil},
		"too deep at the top":    {`<tv>` + nest(maxDepth) + `</tv>`, errTooDeep},
		"tv in tv":               {strings.Repeat("<tv>", maxDepth+1), errTooDeep},
		"deep in a programme":    {`<tv>` + programmeHead + `<title>T</title>` + nest(maxDepth-2) + `</programme></tv>`, nil},
		"too deep in a channel":  {`<tv><channel id="one">` + nest(maxDepth-1) + `</channel></tv>`, errTooDeep},
		"too deep in a title":    {`<tv>` + programmeHead + `<title>` + nest(maxDepth-2) + `</title></programme></tv>`, errTooDeep},
		"attributes":             {`<tv><channel id="one"` + attrs(maxAttrs-1) + `/></tv>`, nil},
		"too many attributes":    {`<tv><channel id="one"` + attrs(maxAttrs) + `/></tv>`, errTooManyAttrs},
		"too many on a skipped":  {`<tv><x` + attrs(maxAttrs+1) + `/></tv>`, errTooManyAttrs},
		"self-closing, repeated": {`<tv>` + strings.Repeat(`<x/>`, 10*maxDepth) + `</tv>`, nil},
		"long names":             {`<tv><channel id="one"><` + name(maxTagName) + ` ` + name(maxTagName) + `="v" xmlns:p="` + name(maxTagName) + `"/></channel></tv>`, nil},
		"an element's long name": {`<tv><` + name(maxTagName+1) + `/></tv>`, errLongTagName},
		"an attribute's":         {`<tv><x ` + name(maxTagName+1) + `="v"/></tv>`, errLongTagName},
		"a long name space":      {`<tv><x xmlns:p="` + name(maxTagName+1) + `"/></tv>`, errLongTagName},
		"a long default one":     {`<tv><x xmlns="` + name(maxTagName+1) + `"/></tv>`, errLongTagName},
		"a long prefix":          {`<tv><x xmlns:` + name(maxTagName+1) + `="urn:example"/></tv>`, errLongTagName},
		"a long tv":              {`<tv` + name(maxTagName) + `></tv>`, errLongTagName},
	} {
		_, _, err := parseAll(c.input)
		if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// Only the first declaration of an encoding counts: Go's XML reader asks
// for a reader at each, and each put a reader on top of the one before,
// through which every later byte passed, so a guide of many took memory and
// time without end.
func TestEncodingDeclaredAgain(t *testing.T) {
	const latin = `<?xml version="1.0" encoding="ISO-8859-1"?>`
	input := latin + `<tv>` + strings.Repeat(latin, 20_000) + programmeHead + "<title>Caf\xe9</title></programme>" +
		`<?xml version="1.0" encoding="windows-1252"?></tv>`
	var titles []string
	var err error
	allocated := memtest.Allocated(func() {
		var r io.Reader
		if r, err = Open(strings.NewReader(input)); err == nil {
			_, err = Parse(r, Handler{Programme: func(p Programme) error { titles = append(titles, p.Title); return nil }})
		}
	})
	if err != nil || len(titles) != 1 || titles[0] != "Café" || allocated > 32 {
		t.Errorf("%d KiB of XML: %v, %q, %.0f MiB allocated", len(input)>>10, err, titles, allocated)
	}
}

// gzipOf packs head, then unit n times, then tail.
func gzipOf(head, unit string, n int, tail string) []byte {
	var b bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	io.WriteString(zw, head)
	chunk := strings.Repeat(unit, max(1, (64<<10)/len(unit)))
	for i := 0; i < n; i += len(chunk) / len(unit) {
		io.WriteString(zw, chunk)
	}
	io.WriteString(zw, tail)
	zw.Close()
	return b.Bytes()
}

// A small gzip file that unpacks to one long text, or to elements nested
// without end, stops early and takes little memory: the reader held all of
// either, and the second took many times its size.
func TestSmallGuidesThatUnpackToMuch(t *testing.T) {
	for name, file := range map[string][]byte{
		"one long description": gzipOf(`<tv><channel id="one"><display-name>One</display-name></channel>`+
			programmeHead+`<title>News</title><desc>`, "a", 64<<20, `</desc></programme></tv>`),
		"one long comment": gzipOf(`<tv><!--`, "<a", 32<<20, `--></tv>`),
		"nested elements":  gzipOf(`<tv>`, "<tv>", 16<<20, ``),
		"name spaces":      gzipOf(`<tv>`, `<x xmlns:p="urn:example" xmlns:q="urn:example">`, 1<<20, ``),
		"long names":       gzipOf(`<tv>`, `<`+strings.Repeat("a", maxTagName)+`>`, 1<<20, ``),
	} {
		var err error
		peak := memtest.Peak(func() {
			var r io.Reader
			if r, err = Open(bytes.NewReader(file)); err == nil {
				_, err = Parse(r, Handler{})
			}
		})
		if err == nil || peak > 16 {
			t.Errorf("%s: %d KiB of gzip: %v, %.0f MiB of heap at its peak", name, len(file)>>10, err, peak)
		}
	}
}
