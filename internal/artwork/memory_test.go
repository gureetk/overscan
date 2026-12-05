// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"sync"
	"testing"

	"overscan.gureet.ca/internal/memtest"
)

// flatPNG makes a PNG of w×h pixels in RGBA of depth bits a sample, all
// of them transparent, without making the picture itself.
func flatPNG(t testing.TB, w, h int, depth byte) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(name string, data []byte) {
		b.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
		b.WriteString(name)
		b.Write(data)
		b.Write(binary.BigEndian.AppendUint32(nil, crc32.Update(crc32.ChecksumIEEE([]byte(name)), crc32.IEEETable, data)))
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(w))
	header = binary.BigEndian.AppendUint32(header, uint32(h))
	chunk("IHDR", append(header, depth, 6, 0, 0, 0)) // RGBA, not interlaced
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
	row := make([]byte, 1+4*int(depth/8)*w)
	for range h {
		zw.Write(row)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	chunk("IDAT", z.Bytes())
	chunk("IEND", nil)
	if b.Len() > maxFetchBytes {
		t.Fatalf("a PNG of %d bytes", b.Len())
	}
	return b.Bytes()
}

// TestPictureThatTakesTooMuchToDecode checks that a picture within the
// caps on its file and its pixels, whose decoder would take more than the
// budget, is refused before it is decoded.
func TestPictureThatTakesTooMuchToDecode(t *testing.T) {
	data := flatPNG(t, 4096, 4096, 16) // 128 MiB once decoded
	c := New(t.TempDir(), quiet(), "test")
	var err error
	peak := memtest.Peak(func() {
		_, _, err = c.GetWith(context.Background(), PosterKind, "http://img.example/deep.png", func() ([]byte, error) {
			return data, nil
		})
	})
	if !errors.Is(err, ErrUnusable) {
		t.Errorf("kept: %v", err)
	}
	if peak > 16 {
		t.Errorf("took %.0f MiB to refuse", peak)
	}
}

// TestLargePictureKept checks that a large picture, here one of 4K at 16
// bits a sample, is kept, and takes no more than the budget to keep.
func TestLargePictureKept(t *testing.T) {
	data := flatPNG(t, 3840, 2160, 16) // 63 MiB once decoded
	c := New(t.TempDir(), quiet(), "test")
	var err error
	peak := memtest.Peak(func() {
		_, _, err = c.GetWith(context.Background(), BackdropKind, "http://img.example/wide.png", func() ([]byte, error) {
			return data, nil
		})
	})
	if err != nil {
		t.Error(err)
	}
	if peak > maxWorkBytes>>20 {
		t.Errorf("took %.0f MiB", peak)
	}
}

// TestPicturesWorkedOnAtOnce checks that pictures fetched at once share
// the budget, so that large ones are worked on one after another. The
// budget here is smaller than the server's, so that it runs quickly.
func TestPicturesWorkedOnAtOnce(t *testing.T) {
	data := flatPNG(t, 1600, 1200, 8) // 7 MiB once decoded, and 3 MiB more to scale
	c := New(t.TempDir(), quiet(), "test")
	c.work = newBudget(16 << 20)
	peak := memtest.Peak(func() {
		var wg sync.WaitGroup
		for i := range maxFetches {
			wg.Go(func() {
				address := fmt.Sprintf("http://img.example/%d.png", i)
				if _, _, err := c.GetWith(context.Background(), PosterKind, address, func() ([]byte, error) {
					return data, nil
				}); err != nil {
					t.Errorf("%s: %v", address, err)
				}
			})
		}
		wg.Wait()
	})
	if peak > 16 {
		t.Errorf("%d pictures at once took %.0f MiB", maxFetches, peak)
	}
}

// fitWhole is Fit as it was, on a copy of the whole picture.
func fitWhole(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := fitSize(sw, sh, w, h)
	src := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		y0, y1 := y*sh/dh, max(y*sh/dh+1, (y+1)*sh/dh)
		for x := range dw {
			x0, x1 := x*sw/dw, max(x*sw/dw+1, (x+1)*sw/dw)
			var r, g, bl, a, n int
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					p := src.Pix[sy*src.Stride+sx*4:]
					r, g, bl, a = r+int(p[0]), g+int(p[1]), bl+int(p[2]), a+int(p[3])
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), uint8(a / n)})
		}
	}
	return dst
}

// TestFitInStrips checks that Fit reads a picture a strip at a time, and
// that what it makes is what it made from a copy of the whole picture.
func TestFitInStrips(t *testing.T) {
	pattern := image.NewNRGBA(image.Rect(0, 0, 1001, 777))
	for y := range 777 {
		for x := range 1001 {
			pattern.SetNRGBA(x, y, color.NRGBA{uint8(x * 7), uint8(y * 13), uint8(x ^ y), uint8(x + y)})
		}
	}
	for _, tc := range []struct {
		img  image.Image
		w, h int
	}{
		{pattern, LogoWidth, LogoHeight},
		{pattern, 96, 144},
		{pattern, 1000, 3},
		{pattern, 3, 1000},
		{pattern.SubImage(image.Rect(13, 21, 900, 700)), 240, 360},
		{pattern, 2000, 2000}, // as it is
	} {
		got, want := Fit(tc.img, tc.w, tc.h), fitWhole(tc.img, tc.w, tc.h)
		if !got.Bounds().Eq(want.Bounds()) || !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("%v within %d×%d: not as from the whole picture", tc.img.Bounds(), tc.w, tc.h)
		}
	}

	big := image.NewNRGBA(image.Rect(0, 0, 3000, 2000))
	if n := memtest.Allocated(func() { Fit(big, PosterKind.Width, PosterKind.Height) }); n > 1 {
		t.Errorf("a picture of 3000×2000 took %.1f MiB to scale", n)
	}
}
