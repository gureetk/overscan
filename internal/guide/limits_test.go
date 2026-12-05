// SPDX-License-Identifier: AGPL-3.0-or-later

package guide

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/memtest"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/xmltv"
)

// A source's guide with one description far past the longest token that
// a guide may hold is not read, says why, and takes little memory: the
// reader held the whole description.
func TestGuideWithOneLongText(t *testing.T) {
	h := newHarness(t, source.TypeXtream)
	ctx := context.Background()
	if _, err := h.g.Read(ctx, h.settings(source.TypeXtream), h.id); err != nil {
		t.Fatal(err)
	}
	// Packed beforehand, so that the test's server takes no memory.
	head, tail, _ := strings.Cut(guideXML, "The day's news.")
	var packed bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	io.WriteString(zw, head)
	for range 64 {
		zw.Write(bytes.Repeat([]byte("a"), 1<<20))
	}
	io.WriteString(zw, tail)
	zw.Close()
	h.set(func(h *harness) { h.body = packed.String() })
	var err error
	peak := memtest.Peak(func() { _, err = h.g.Read(ctx, h.settings(source.TypeXtream), h.id) })
	if err == nil || !strings.Contains(err.Error(), "longer than 1 MiB") || peak > 32 {
		t.Errorf("%v, %.0f MiB of heap at its peak", err, peak)
	}
	if got := h.titles("Example News"); got != "Early News 17:00-18:00, Evening News 18:00-19:00" {
		t.Errorf("the guide changed: %q", got)
	}
	if src, _ := h.st.Source(ctx, h.id); !strings.Contains(src.Guide.Error, "longer than 1 MiB") {
		t.Errorf("state %+v", src.Guide)
	}
}

// emptyMembers writes gzip members that each unpack to nothing, until the
// client goes.
func emptyMembers(w io.Writer) {
	var b bytes.Buffer
	for range 1000 {
		zw := gzip.NewWriter(&b)
		zw.Close()
	}
	for {
		if _, err := w.Write(b.Bytes()); err != nil {
			return
		}
	}
}

// What a guide's server sends is counted as well as what it unpacks to, so
// gzip that unpacks to next to nothing ends at the cap rather than at the
// fetch's timeout: as a gzip file, and as gzip that the server packs.
func TestGzipThatUnpacksToNothing(t *testing.T) {
	for _, encoded := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if encoded {
				w.Header().Set("Content-Encoding", "gzip")
			}
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, "")
			emptyMembers(w)
		}))
		h := newHarness(t, source.TypeM3U)
		h.g.maxBytes = 4 << 20
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		body, err := h.g.fetch(ctx, srv.URL+"/guide.xml.gz", "", false)
		if err == nil {
			var r io.Reader
			if r, err = xmltv.Open(body); err == nil {
				_, err = xmltv.Parse(&capReader{r: r, left: h.g.maxBytes}, xmltv.Handler{})
			}
			body.Close()
		}
		cancel()
		srv.Close()
		if !errors.Is(err, errTooLarge) {
			t.Errorf("packed by the server %v: %v", encoded, err)
		}
	}
}

// A gzip file that its server packs again is counted between the two
// unpackings too: there, gzip of next to nothing was not counted at all.
func TestGzipFilePackedAgain(t *testing.T) {
	var middle bytes.Buffer
	zw := gzip.NewWriter(&middle)
	emptyMembers(&limitedWriter{zw, 16 << 20})
	zw.Close()
	h := newHarness(t, source.TypeM3U)
	h.g.maxBytes = 1 << 20
	body, err := h.g.counted(bytes.NewReader(middle.Bytes()), "gzip")
	if err == nil {
		var r io.Reader
		if r, err = xmltv.Open(body); err == nil {
			_, err = xmltv.Parse(&capReader{r: r, left: h.g.maxBytes}, xmltv.Handler{})
		}
	}
	if !errors.Is(err, errTooLarge) {
		t.Errorf("%d KiB sent: %v", middle.Len()>>10, err)
	}
}

// limitedWriter takes at most n bytes, and then fails.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(b []byte) (int, error) {
	if len(b) > l.n {
		return 0, io.ErrShortWrite
	}
	l.n -= len(b)
	return l.w.Write(b)
}

// A guide that its server packs with gzip is unpacked, and a gzip file
// that it packs again too; the client asks for gzip as Go's client does.
func TestGuidePackedByItsServer(t *testing.T) {
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	io.WriteString(zw, guideXML)
	zw.Close()
	for name, c := range map[string]struct {
		body     []byte
		encoding string
	}{
		"plain":           {[]byte(guideXML), ""},
		"packed":          {packed.Bytes(), "gzip"},
		"packed, in caps": {packed.Bytes(), "GZIP"},
		"a file":          {packed.Bytes(), ""},
		"a file, packed": {func() []byte {
			var b bytes.Buffer
			zw := gzip.NewWriter(&b)
			zw.Write(packed.Bytes())
			zw.Close()
			return b.Bytes()
		}(), "gzip"},
		"nothing, packed": {nil, "gzip"},
	} {
		asked := ""
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = r.Header.Get("Accept-Encoding")
			if c.encoding != "" {
				w.Header().Set("Content-Encoding", c.encoding)
			}
			w.Write(c.body)
		}))
		h := newHarness(t, source.TypeM3U)
		h.g.maxBytes = 1 << 20
		programmes := 0
		body, err := h.g.fetch(context.Background(), srv.URL+"/guide.xml", "", false)
		if err == nil {
			var r io.Reader
			if r, err = xmltv.Open(body); err == nil {
				_, err = xmltv.Parse(r, xmltv.Handler{Programme: func(xmltv.Programme) error { programmes++; return nil }})
			}
			body.Close()
		}
		srv.Close()
		if c.body == nil {
			if !errors.Is(err, xmltv.ErrNotXMLTV) {
				t.Errorf("%s: %v", name, err)
			}
		} else if err != nil || programmes != 9 || asked != "gzip" {
			t.Errorf("%s: %v, %d programmes, asked for %q", name, err, programmes, asked)
		}
	}
}

// adds keeps what a matcher adds.
type adds []store.GuideProgramme

func (a *adds) Add(_ context.Context, p store.GuideProgramme) error {
	*a = append(*a, p)
	return nil
}

// A read lists at most maxListed of a guide's channels, and about
// maxListedBytes of their text; a programme of a channel past either still
// goes to the source's channel with its guide ID.
func TestChannelsPastTheListedCaps(t *testing.T) {
	m := newMatcher([]store.GuideChannel{{ID: 1, Name: "Last", XMLTVID: "last.example"}}, now)
	for i := range maxListed + 5 {
		m.channel(xmltv.Channel{ID: fmt.Sprintf("c%d.example", i), Names: []string{"Channel"}})
	}
	m.channel(xmltv.Channel{ID: "last.example", Names: []string{"Last"}, Icon: "http://img.example/last.png"})
	if len(m.named) != maxListed || m.skipped != 6 {
		t.Errorf("%d listed, %d skipped", len(m.named), m.skipped)
	}
	var got adds
	m.programme(context.Background(), xmltv.Programme{Channel: "last.example", Start: now, Stop: now.Add(time.Hour), Title: "On"}, &got)
	if len(got) != 1 || got[0].ChannelID != 1 || len(m.icons) != 0 {
		t.Errorf("%+v, icons %v", got, m.icons)
	}

	m = newMatcher(nil, now)
	names := make([]string, 8)
	for i := range names {
		names[i] = strings.Repeat(string(rune('a'+i)), xmltv.MaxNameLen)
	}
	icon := "http://img.example/" + strings.Repeat("i", xmltv.MaxIconLen-30)
	for i := range maxListed {
		m.channel(xmltv.Channel{ID: fmt.Sprintf("%0200d", i), Names: names, Icon: icon})
	}
	if m.namedBytes > maxListedBytes || len(m.named) < maxListedBytes/5000 || len(m.named)+m.skipped != maxListed {
		t.Errorf("%d listed in %d bytes, %d skipped", len(m.named), m.namedBytes, m.skipped)
	}
}

// A guide's programmes without stops wait one for each channel that they
// go to, however many IDs the guide makes up for it; and a programme of a
// channel that the guide did not list is not remembered.
func TestProgrammesOfMadeUpIDs(t *testing.T) {
	m := newMatcher([]store.GuideChannel{{ID: 1, Name: "One", XMLTVID: "channel-one.example"}}, now)
	var got adds
	ctx := context.Background()
	const n = 20_000
	for i := range n {
		// The guide ID in upper and lower case, by the bits of i.
		id := []byte("channel-one.example")
		for b, letter := 0, 0; b < len(id); b++ {
			if id[b] >= 'a' && id[b] <= 'z' {
				if i&(1<<letter) != 0 {
					id[b] -= 'a' - 'A'
				}
				letter++
			}
		}
		start := now.Add(time.Duration(i) * time.Minute)
		if err := m.programme(ctx, xmltv.Programme{Channel: string(id), Start: start, Title: "T"}, &got); err != nil {
			t.Fatal(err)
		}
		if err := m.programme(ctx, xmltv.Programme{Channel: fmt.Sprintf("made-up-%d", i), Start: start, Title: "T"}, &got); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.pending) != 1 || len(m.targets) != 0 {
		t.Errorf("%d waiting, %d channels remembered", len(m.pending), len(m.targets))
	}
	// Each took its stop from the next, to the channel with the guide ID;
	// the last waits. Those that end before what is kept are left out.
	for i, p := range got {
		if p.ChannelID != 1 || !p.Stop.Equal(p.Start.Add(time.Minute)) {
			t.Fatalf("programme %d: %+v", i, p)
		}
	}
	if len(got) == 0 || !got[len(got)-1].Start.Equal(now.Add((n-2)*time.Minute)) {
		t.Errorf("%d kept", len(got))
	}
}

// Two channels that the guide lists, whose IDs differ only in case, each
// keep their own programme waiting for its stop.
func TestWaitingProgrammesOfIDsInOtherCase(t *testing.T) {
	m := newMatcher([]store.GuideChannel{{ID: 1, Name: "One"}, {ID: 2, Name: "Two"}}, now)
	m.channel(xmltv.Channel{ID: "One.example", Names: []string{"One"}})
	m.channel(xmltv.Channel{ID: "one.example", Names: []string{"Two"}})
	var got adds
	for i, id := range []string{"One.example", "one.example", "One.example", "one.example", "One.example"} {
		p := xmltv.Programme{Channel: id, Start: now.Add(time.Duration(i) * 30 * time.Minute), Title: fmt.Sprint(i)}
		if err := m.programme(context.Background(), p, &got); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]int64{"0": 1, "1": 2, "2": 1}
	for _, p := range got {
		if want[p.Title] != p.ChannelID || !p.Stop.Equal(p.Start.Add(time.Hour)) {
			t.Errorf("%+v", p)
		}
		delete(want, p.Title)
	}
	if len(want) != 0 {
		t.Errorf("not kept: %v", want)
	}
}

// A guide that lists a great many channels, from a small gzip file, takes
// little memory: the read kept every channel until the first programme.
func TestGuideOfMillionsOfChannels(t *testing.T) {
	var b bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	io.WriteString(zw, "<tv>")
	for i := range 2_000_000 {
		fmt.Fprintf(zw, `<channel id="c%d"><display-name>Channel</display-name></channel>`, i)
	}
	io.WriteString(zw, `</tv>`)
	zw.Close()
	file := b.Bytes()
	m := newMatcher(nil, now)
	var err error
	peak := memtest.Peak(func() {
		var r io.Reader
		if r, err = xmltv.Open(bytes.NewReader(file)); err == nil {
			_, err = xmltv.Parse(r, xmltv.Handler{Channel: m.channel})
		}
	})
	if err != nil || len(m.named) != maxListed || peak > 64 {
		t.Errorf("%d KiB of gzip: %v, %d listed, %.0f MiB of heap at its peak", len(file)>>10, err, len(m.named), peak)
	}
}
