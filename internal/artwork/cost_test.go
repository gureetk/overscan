// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/memtest"
)

// jpegFile makes the markers of a JPEG file up to its frame, after the
// segments in before: a frame of w×h, marked sof, whose components are
// given as pairs of their identifier and their sampling.
func jpegFile(sof byte, w, h int, comps []byte, before ...[]byte) []byte {
	b := []byte{0xff, 0xd8}
	for _, seg := range before {
		b = append(b, seg...)
	}
	n := 8 + 3*len(comps)/2
	b = append(b, 0xff, sof, byte(n>>8), byte(n), 8, byte(h>>8), byte(h), byte(w>>8), byte(w), byte(len(comps)/2))
	for i := 0; i < len(comps); i += 2 {
		b = append(b, comps[i], comps[i+1], 0)
	}
	return append(b, 0xff, 0xd9)
}

var (
	jfifSegment  = []byte{0xff, 0xe0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	adobeSegment = func(transform byte) []byte {
		return []byte{0xff, 0xee, 0, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, transform}
	}
	ycc420 = []byte{1, 0x22, 2, 0x11, 3, 0x11}
	ycc444 = []byte{1, 0x11, 2, 0x11, 3, 0x11}
)

// TestJPEGCost checks the reckoning of what Go's JPEG decoder allocates,
// from headers made up, for a picture of 1000×600. With samples of 2×2 at
// most, it is 63×38 MCUs of 16×16; with 1×1, 125×75 of 8×8.
func TestJPEGCost(t *testing.T) {
	const (
		full420 = 64 * 63 * 38 * 4 // the samples of a component at full size, in MCUs of 16×16
		full444 = 64 * 125 * 75    // in MCUs of 8×8
		rgba    = 4 * 1000 * 600
	)
	for _, tc := range []struct {
		name string
		data []byte
		want int64
	}{
		{"4:2:0", jpegFile(0xc0, 1000, 600, ycc420, jfifSegment), full420 * 3 / 2},
		{"4:2:0, progressive", jpegFile(0xc2, 1000, 600, ycc420, jfifSegment), full420 * 3 / 2 * 5},
		{"4:2:0, extended", jpegFile(0xc1, 1000, 600, ycc420), full420 * 3 / 2},
		{"4:4:4", jpegFile(0xc0, 1000, 600, ycc444, jfifSegment), full444 * 3},
		{"4:4:4, progressive", jpegFile(0xc2, 1000, 600, ycc444), full444 * 3 * 5},
		{"Cb and Cr sampled unlike each other", jpegFile(0xc0, 1000, 600, []byte{1, 0x22, 2, 0x21, 3, 0x11}), full420 * 3},
		{"Y not sampled the most", jpegFile(0xc0, 1000, 600, []byte{1, 0x11, 2, 0x22, 3, 0x22}), full420 * 3},
		{"a ratio with no picture", jpegFile(0xc0, 1000, 600, []byte{1, 0x14, 2, 0x11, 3, 0x11}), 64 * 125 * 19 * 4 * 3},
		{"4:1:1", jpegFile(0xc0, 1000, 600, []byte{1, 0x41, 2, 0x11, 3, 0x11}), 64 * 32 * 75 * 4 * 3 / 2},
		{"grey", jpegFile(0xc0, 1000, 600, []byte{1, 0x11}), full444},
		{"grey, sampled as if it were not", jpegFile(0xc0, 1000, 600, []byte{1, 0x22}), full444},
		{"grey, progressive", jpegFile(0xc2, 1000, 600, []byte{1, 0x11}), full444 * 5},
		{"CMYK", jpegFile(0xc0, 1000, 600, []byte{1, 0x11, 2, 0x11, 3, 0x11, 4, 0x11}, adobeSegment(0)), full444*4 + rgba},
		{"CMYK, progressive", jpegFile(0xc2, 1000, 600, []byte{1, 0x11, 2, 0x11, 3, 0x11, 4, 0x11}, adobeSegment(2)),
			full444*4 + rgba + 4*full444*4},
		{"RGB, as Adobe marks it", jpegFile(0xc0, 1000, 600, ycc444, adobeSegment(0)), full444*3 + rgba},
		{"RGB, as its components are named", jpegFile(0xc0, 1000, 600, []byte{'R', 0x11, 'G', 0x11, 'B', 0x11}), full444*3 + rgba},
		{"named RGB, but JFIF", jpegFile(0xc0, 1000, 600, []byte{'R', 0x11, 'G', 0x11, 'B', 0x11}, jfifSegment), full444 * 3},
		{"named RGB, but Adobe's YCbCr", jpegFile(0xc0, 1000, 600, []byte{'R', 0x11, 'G', 0x11, 'B', 0x11}, adobeSegment(1)),
			full444*3 + rgba},
		{"JFIF, then another APP0", jpegFile(0xc0, 1000, 600, ycc444, jfifSegment, adobeSegment(0),
			[]byte{0xff, 0xe0, 0, 7, 'J', 'F', 'X', 'X', 0}), full444*3 + rgba},
		{"fill bytes and stuffing between segments", jpegFile(0xc0, 1000, 600, ycc420, []byte{0, 0xff, 0, 0xff, 0xff}), full420 * 3 / 2},
	} {
		got, ok := jpegCost(tc.data)
		if !ok || got != tc.want {
			t.Errorf("%s: %d %v, want %d", tc.name, got, ok, tc.want)
		}
	}
	for name, data := range map[string][]byte{
		"empty":           nil,
		"not a JPEG":      []byte("\x89PNG\r\n\x1a\n"),
		"no frame":        {0xff, 0xd8, 0xff, 0xd9},
		"cut short":       jpegFile(0xc0, 1000, 600, ycc420)[:12],
		"two components":  jpegFile(0xc0, 1000, 600, []byte{1, 0x11, 2, 0x11}),
		"five components": jpegFile(0xc0, 1000, 600, []byte{1, 0x11, 2, 0x11, 3, 0x11, 4, 0x11, 5, 0x11}),
		"lossless":        jpegFile(0xc3, 1000, 600, ycc444),
	} {
		if got, ok := jpegCost(data); ok {
			t.Errorf("%s: %d", name, got)
		}
	}
}

// FuzzJPEGCost checks that the reckoning never fails on what the decoder
// reads, and finds a frame wherever the decoder finds one.
func FuzzJPEGCost(f *testing.F) {
	f.Add(jpegFile(0xc0, 1000, 600, ycc420, jfifSegment))
	f.Add(jpegFile(0xc2, 640, 480, []byte{1, 0x11, 2, 0x11, 3, 0x11, 4, 0x11}, adobeSegment(2)))
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 20, 10)), nil)
	f.Add(b.Bytes())
	// The PNG and GIF headers that the reckoning reads too.
	b.Reset()
	png.Encode(&b, image.NewGray(image.Rect(0, 0, 20, 10)))
	f.Add(withChunk(b.Bytes(), "tRNS", []byte{0, 7}))
	b.Reset()
	gif.Encode(&b, image.NewPaletted(image.Rect(0, 0, 20, 10), palette.Plan9), nil)
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, data []byte) {
		pngTransparent(data)
		pngInterlaced(data)
		gifInterlaced(data)
		_, ok := jpegCost(data)
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 && !ok {
			t.Errorf("no frame found in a JPEG of %d×%d", cfg.Width, cfg.Height)
		}
	})
}

// TestDecodeCost checks the reckoning against what Go's decoders allocate,
// for the formats that Go's encoders make. The other formats were checked
// against pictures made elsewhere.
func TestDecodeCost(t *testing.T) {
	const w, h = 1200, 800
	pictures := map[string]image.Image{}
	for name, img := range map[string]image.Image{
		"grey":         image.NewGray(image.Rect(0, 0, w, h)),
		"grey, 16 bit": image.NewGray16(image.Rect(0, 0, w, h)),
		"palette":      image.NewPaletted(image.Rect(0, 0, w, h), palette.Plan9),
		"RGBA":         image.NewNRGBA(image.Rect(0, 0, w, h)),
		"RGBA, 16 bit": image.NewNRGBA64(image.Rect(0, 0, w, h)),
	} {
		// A pattern, so that the file is not tiny.
		pix := reflect.ValueOf(img).Elem().FieldByName("Pix").Bytes()
		for i := range pix {
			pix[i] = byte(i*7 + i>>9)
		}
		pictures[name] = img
	}
	for name, img := range pictures {
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		checkDecodeCost(t, "PNG, "+name, b.Bytes())
		if name == "grey" || name == "grey, 16 bit" {
			// A shade that is transparent, which makes the decoder give
			// a picture with transparency.
			checkDecodeCost(t, "PNG, "+name+", with a transparent shade", withChunk(b.Bytes(), "tRNS", []byte{0, 7}))
		}
	}
	for _, name := range []string{"grey", "RGBA"} {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, pictures[name], nil); err != nil {
			t.Fatal(err)
		}
		checkDecodeCost(t, "JPEG, "+name, b.Bytes())
	}
	var b bytes.Buffer
	if err := gif.Encode(&b, pictures["palette"], nil); err != nil {
		t.Fatal(err)
	}
	checkDecodeCost(t, "GIF", b.Bytes())
	checkDecodeCost(t, "GIF, interlaced", interlaced(t, b.Bytes()))
}

// withChunk puts a chunk into a PNG file after its header.
func withChunk(data []byte, name string, payload []byte) []byte {
	const afterIHDR = 8 + 12 + 13
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	chunk = append(append(chunk, name...), payload...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	return slices.Concat(data[:afterIHDR], chunk, data[afterIHDR:])
}

// interlaced marks the first frame of a GIF file that Go's encoder wrote,
// which has a colour table of 256 colours and no extension, as interlaced.
// Its rows are then read in another order, which the test does not mind.
func interlaced(t *testing.T, data []byte) []byte {
	const descriptor = 13 + 3*256
	if data[10]&0x87 != 0x87 || data[descriptor] != 0x2c {
		t.Fatalf("not a GIF of the expected layout: % x", data[:16])
	}
	data = slices.Clone(data)
	data[descriptor+9] |= 0x40
	return data
}

// checkDecodeCost checks that a picture's decoder allocates no more than
// the reckoning, and not much less.
func checkDecodeCost(t *testing.T, name string, data []byte) {
	t.Helper()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	want := float64(decodeCost(data, format, cfg)) / (1 << 20)
	got := memtest.Allocated(func() {
		if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	})
	// What the decoders allocate besides the picture: their tables and
	// buffers, and for PNG the inflater's tables, which it makes again for
	// each block of the file, and lets go of.
	if got > want+0.25+float64(len(data))/(1<<20) || got < want*0.9 {
		t.Errorf("%s: allocates %.2f MiB, reckoned %.2f MiB", name, got, want)
	}
}

// TestBudgetTakesTurns checks that a small picture does not pass a large
// one that waits for the budget, so that the large one is not kept
// waiting for ever.
func TestBudgetTakesTurns(t *testing.T) {
	b := newBudget(10)
	b.take(10)
	waiting := func(n uint64) {
		for {
			b.mu.Lock()
			next := b.next
			b.mu.Unlock()
			if next == n {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	for i, n := range []int64{8, 1} {
		name := []string{"large", "small"}[i]
		wg.Go(func() {
			b.take(n)
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
		})
		waiting(uint64(i + 2))
	}
	b.give(1)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if len(order) != 0 {
		t.Errorf("%v took the budget before the large one", order)
	}
	mu.Unlock()
	b.give(9)
	wg.Wait()
	if len(order) != 2 || b.left != 1 {
		t.Errorf("took %v, %d left", order, b.left)
	}
}
