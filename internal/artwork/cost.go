// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"encoding/binary"
	"image"
	"image/color"
	"sync"
)

// What a picture takes to work on. The caps on what is fetched and on its
// pixels bound a picture's file and its size, not the memory that its
// decoder takes, which depends on its format: a progressive JPEG keeps
// four bytes for each of its samples while it is decoded, and a PNG of
// 16 bits a sample eight bytes for each pixel. So the memory that a
// picture takes to decode and scale is reckoned from its header before it
// is decoded, and the pictures that are worked on at once share a budget
// of it.

// maxWorkBytes is the most memory that one picture may take to decode and
// scale, by its reckoning, and what the pictures worked on at once share.
// It is above what a 4K picture takes, whatever its format, unless it is a
// progressive JPEG in full colour or of four components, or an interlaced
// PNG of 16 bits a sample.
const maxWorkBytes = 96 << 20

// workCost reckons the memory that decoding a picture and scaling it to
// fit within w×h takes, from its header: what its decoder allocates, a
// strip of its rows that Fit reads at a time, and the scaled picture with
// its copies. format and cfg are what image.DecodeConfig gave for data.
func workCost(data []byte, format string, cfg image.Config, w, h int) int64 {
	// Fit reads a strip of the rows that make one row of what it makes.
	_, dh := fitSize(cfg.Width, cfg.Height, w, h)
	strip := (int64(cfg.Height)/int64(dh) + 2) * int64(cfg.Width) * 4
	// The scaled picture, on the page's background for JPEG, and encoded,
	// and what the decoders and encoders keep besides.
	scaled := 3*int64(w)*int64(h)*4 + 2<<20
	return decodeCost(data, format, cfg) + strip + scaled
}

// decodeCost reckons the memory that the decoder of a format allocates for
// a picture.
func decodeCost(data []byte, format string, cfg image.Config) int64 {
	pixels := int64(cfg.Width) * int64(cfg.Height)
	switch format {
	case "jpeg":
		if n, ok := jpegCost(data); ok {
			return n
		}
		// A header that is read here otherwise than the decoder reads it:
		// the most that the decoder takes for a pixel.
		return 28 * pixels
	case "png":
		n := bytesPerPixel(cfg.ColorModel) * pixels
		if gray := cfg.ColorModel == color.GrayModel || cfg.ColorModel == color.Gray16Model; gray && pngTransparent(data) {
			// A grey picture with a transparent shade is decoded into
			// NRGBA, or NRGBA64 at 16 bits a sample, which the header's
			// colour model does not say.
			n *= 4
		}
		if pngInterlaced(data) {
			// The decoder reads each of the seven passes into a picture of
			// its own, then copies it into the whole.
			n *= 2
		}
		return n
	case "gif":
		// The first frame, one byte a pixel, and as much again to put its
		// rows in order if it is interlaced.
		if gifInterlaced(data) {
			return 2 * pixels
		}
		return pixels
	}
	return 8 * pixels
}

// bytesPerPixel is what a decoded picture of a colour model takes for each
// pixel.
func bytesPerPixel(m color.Model) int64 {
	switch m {
	case color.GrayModel:
		return 1
	case color.Gray16Model:
		return 2
	case color.RGBAModel, color.NRGBAModel:
		return 4
	}
	if _, ok := m.(color.Palette); ok {
		return 1
	}
	return 8
}

// pngInterlaced reports whether a PNG file says that it is interlaced.
func pngInterlaced(data []byte) bool {
	// The signature, then IHDR: its length and name, width, height, bit
	// depth, colour type, compression and filter, then the interlace.
	return len(data) > 28 && string(data[12:16]) == "IHDR" && data[28] != 0
}

// pngTransparent reports whether a PNG file has a tRNS chunk before its
// first IDAT, which makes its decoder give a picture with transparency.
func pngTransparent(data []byte) bool {
	// The signature, then chunks: a length, a name, the data and a CRC.
	for i := 8; i+8 <= len(data); {
		n := int64(binary.BigEndian.Uint32(data[i:]))
		switch string(data[i+4 : i+8]) {
		case "tRNS":
			return true
		case "IDAT", "IEND":
			return false
		}
		if n > int64(len(data)-i-12) {
			return false
		}
		i += 12 + int(n)
	}
	return false
}

// gifInterlaced reports whether the first frame of a GIF file is
// interlaced, or the file cannot be read as far as it.
func gifInterlaced(data []byte) bool {
	// The header and the logical screen's descriptor, then its colour
	// table, if any.
	if len(data) < 13 {
		return true
	}
	i := 13
	if data[10]&0x80 != 0 {
		i += 3 << (data[10]&7 + 1)
	}
	for i < len(data) {
		switch data[i] {
		case 0x2c:
			// The frame's descriptor: where it is, its size, and its flags.
			return i+9 >= len(data) || data[i+9]&0x40 != 0
		case 0x21:
			// An extension: its label, then blocks that each give their
			// length, up to one of none.
			i += 2
			for i < len(data) && data[i] != 0 {
				i += 1 + int(data[i])
			}
			i++
		default:
			return true
		}
	}
	return true
}

// jpegCost reckons what Go's JPEG decoder allocates for a JPEG file, from
// its markers as the decoder reads them: the picture at the size of its
// MCUs, which is in full colour where its components are sampled in a way
// that the decoder expands; the black of four components and the picture
// that it converts them into, or the RGB picture that it converts a
// picture of red, green and blue into; and, for a progressive JPEG, four
// bytes for each sample of each component. It returns false for a file
// whose frame it cannot find.
func jpegCost(data []byte) (int64, bool) {
	type component struct {
		id   byte
		h, v int64
	}
	var (
		comps         []component
		width, height int64
		progressive   bool
		jfif, adobe   bool
		transform     byte
	)
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
		return 0, false
	}
	for i := 2; i+1 < len(data); {
		// Between segments, and in a scan's data, anything but a marker is
		// passed over, as the decoder does: 0xff 0x00 is a 0xff of the
		// data, and 0xff may be repeated before a marker.
		if data[i] != 0xff || data[i+1] == 0x00 || data[i+1] == 0xff {
			i++
			continue
		}
		marker := data[i+1]
		if marker == 0xd9 { // the end of the picture
			break
		}
		if marker >= 0xd0 && marker <= 0xd7 { // a restart, without a length
			i += 2
			continue
		}
		if i+3 >= len(data) {
			break
		}
		n := int(data[i+2])<<8 | int(data[i+3])
		if n < 2 || i+2+n > len(data) {
			break
		}
		seg := data[i+4 : i+2+n]
		i += 2 + n
		switch {
		case marker == 0xe0 && len(seg) >= 5: // APP0
			jfif = string(seg[:5]) == "JFIF\x00"
		case marker == 0xee && len(seg) >= 12: // APP14
			if string(seg[:5]) == "Adobe" {
				adobe, transform = true, seg[11]
			}
		case marker >= 0xc0 && marker <= 0xc2 && comps == nil: // the frame
			if len(seg) < 6 || seg[5] != 1 && seg[5] != 3 && seg[5] != 4 || len(seg) < 6+3*int(seg[5]) {
				return 0, false
			}
			height, width = int64(seg[1])<<8|int64(seg[2]), int64(seg[3])<<8|int64(seg[4])
			progressive = marker == 0xc2
			for c := range int(seg[5]) {
				hv := seg[7+3*c]
				comps = append(comps, component{id: seg[6+3*c], h: max(1, int64(hv>>4)), v: max(1, int64(hv&0x0f))})
			}
			if len(comps) == 1 {
				// The decoder reads one component in blocks of 8×8,
				// whatever its sampling says.
				comps[0].h, comps[0].v = 1, 1
			}
		}
	}
	if comps == nil {
		return 0, false
	}
	var maxH, maxV int64 = 1, 1
	for _, c := range comps {
		maxH, maxV = max(maxH, c.h), max(maxV, c.v)
	}
	mxx, myy := (width+8*maxH-1)/(8*maxH), (height+8*maxV-1)/(8*maxV)
	// The samples of each component, in whole blocks.
	samples := make([]int64, len(comps))
	for i, c := range comps {
		samples[i] = 64 * mxx * myy * c.h * c.v
	}
	full := 64 * mxx * myy * maxH * maxV // samples of a component at full size
	var cost int64
	switch len(comps) {
	case 1:
		cost = samples[0]
	default:
		// Cb and Cr at the sizes of their sampling, unless the decoder
		// expands them to full size: where they are sampled unlike each
		// other, where Y is not sampled the most, or where they make a
		// ratio that it has no picture for.
		ratio := maxH/comps[1].h<<4 | maxV/comps[1].v
		standard := ratio == 0x11 || ratio == 0x12 || ratio == 0x21 || ratio == 0x22 || ratio == 0x41 || ratio == 0x42
		if standard && comps[1].h == comps[2].h && comps[1].v == comps[2].v && comps[0].h == maxH && comps[0].v == maxV {
			cost = samples[0] + samples[1] + samples[2]
		} else {
			cost = 3 * full
		}
		rgb := !jfif && (adobe && transform == 0 || comps[0].id == 'R' && comps[1].id == 'G' && comps[2].id == 'B')
		if len(comps) == 4 {
			cost += samples[3] + 4*width*height
		} else if rgb {
			cost += 4 * width * height
		}
	}
	if progressive {
		for _, s := range samples {
			cost += 4 * s
		}
	}
	return cost, true
}

// budget is memory that pictures worked on at once share. A picture
// waits for its turn, first come first served, and then for the memory
// that it takes.
type budget struct {
	size int64

	mu      sync.Mutex
	turned  sync.Cond
	left    int64
	next    uint64 // the turn that the next to ask takes
	serving uint64 // the turn that may take memory now
}

func newBudget(n int64) *budget {
	b := &budget{size: n, left: n}
	b.turned.L = &b.mu
	return b
}

// take waits until n of the budget is free, and takes it. n is at most the
// budget's size.
func (b *budget) take(n int64) {
	b.mu.Lock()
	turn := b.next
	b.next++
	for b.serving != turn || b.left < n {
		b.turned.Wait()
	}
	b.serving++
	b.left -= n
	b.mu.Unlock()
	b.turned.Broadcast()
}

// give gives back n of the budget.
func (b *budget) give(n int64) {
	b.mu.Lock()
	b.left += n
	b.mu.Unlock()
	b.turned.Broadcast()
}
