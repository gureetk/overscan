// SPDX-License-Identifier: AGPL-3.0-or-later

package stalker

import (
	"errors"
	"io"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/memtest"
)

// programmeJSON with a description of n bytes.
func programmeWith(n int) string {
	return `{"name":"A","descr":"` + strings.Repeat("a", n) + `","start_timestamp":"100","stop_timestamp":"200"}`
}

// The JSON reader holds a value whole while it reads it, so each value of
// a guide is held to maxGuideValue, wherever it is: a programme, a value
// skipped beside the guide's data, a channel's value that is not a list,
// and a key.
func TestGuideValuesPastTheLimit(t *testing.T) {
	// A little past it, since the reader reads a little ahead.
	long := strings.Repeat("a", maxGuideValue+4096)
	for name, body := range map[string]string{
		"programme":          `{"js":{"data":{"1":[` + programmeWith(maxGuideValue+4096) + `]}}}`,
		"beside the data":    `{"js":{"other":"` + long + `","data":{}}}`,
		"beside js":          `{"other":["` + long + `"],"js":{"data":{}}}`,
		"a channel's object": `{"js":{"data":{"1":{"a":"` + long + `"}}}}`,
		"a key":              `{"js":{"data":{"` + long + `":[]}}}`,
		// The reader may have read ahead into a value before its count
		// starts, but never more than the value before took.
		"after one just within": `{"js":{"data":{"1":[` + programmeWith(maxGuideValue-200) + `,` + programmeWith(2*maxGuideValue) + `]}}}`,
		"space between two":     `{"js":{"data":{"1":[` + programmeWith(10) + strings.Repeat(" ", maxGuideValue+4096) + `]}}}`,
	} {
		_, err := readGuide(strings.NewReader(body), func(string, Programme) error { return nil })
		if !errors.Is(err, errGuideValue) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Past the cap on the whole guide, the guide says so too.
	_, err := readGuide(&capReader{r: strings.NewReader(`{"js":{"data":{"1":[` + programmeWith(1000) + `]}}}`), left: 100},
		func(string, Programme) error { return nil })
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("past the cap: %v", err)
	}
}

// Values within the limit are read, however many of them a guide holds.
func TestGuideValuesWithinTheLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"js":{"data":{"1":[` + programmeWith(maxGuideValue-200))
	for range 5000 {
		b.WriteString("," + programmeWith(1000))
	}
	b.WriteString(`]}}}`)
	n, long := 0, 0
	_, err := readGuide(strings.NewReader(b.String()), func(_ string, p Programme) error {
		n++
		long = max(long, len(p.Description))
		return nil
	})
	if err != nil || n != 5001 || long != maxGuideValue-200 {
		t.Errorf("%v: %d programmes, the longest description %d bytes", err, n, long)
	}
}

// One long programme takes little memory: the reader held the whole of it,
// several times over.
func TestGuideWithOneLongProgramme(t *testing.T) {
	head := `{"js":{"data":{"1":[{"name":"A","start_timestamp":"100","stop_timestamp":"200","descr":"`
	var err error
	peak := memtest.Peak(func() {
		r := io.MultiReader(strings.NewReader(head), &repeat{b: 'a', n: 256 << 20}, strings.NewReader(`"}]}}}`))
		_, err = readGuide(r, func(string, Programme) error { return nil })
	})
	if !errors.Is(err, errGuideValue) || peak > 16 {
		t.Errorf("%v, %.0f MiB of heap at its peak", err, peak)
	}
}

// repeat gives n bytes of b.
type repeat struct {
	b byte
	n int
}

func (r *repeat) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	p = p[:min(len(p), r.n)]
	for i := range p {
		p[i] = r.b
	}
	r.n -= len(p)
	return len(p), nil
}
