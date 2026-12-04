package render

import (
	"bytes"
	"image"
	"image/jpeg"
)

// Rotate turns img clockwise by 0/90/180/270 degrees (exact, no resampling).
func Rotate(img *image.RGBA, deg int) *image.RGBA {
	if ((deg%360)+360)%360 == 0 {
		return img
	}
	return RotateInto(nil, img, deg)
}

// RotateInto writes img turned clockwise by deg into dst, reusing dst when
// it has the right size (allocating otherwise), and returns it. At 0 degrees
// it is a copy.
func RotateInto(dst, img *image.RGBA, deg int) *image.RGBA {
	deg = ((deg % 360) + 360) % 360
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h
	if deg == 90 || deg == 270 {
		ow, oh = h, w
	}
	out := dst
	if out == nil || out.Rect != image.Rect(0, 0, ow, oh) {
		out = image.NewRGBA(image.Rect(0, 0, ow, oh))
	}
	if deg == 0 {
		for y := 0; y < h; y++ {
			copy(out.Pix[y*out.Stride:y*out.Stride+w*4], img.Pix[y*img.Stride:y*img.Stride+w*4])
		}
		return out
	}
	for y := 0; y < h; y++ {
		src := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w; x++ {
			var dx, dy int
			switch deg {
			case 90:
				dx, dy = h-1-y, x
			case 180:
				dx, dy = w-1-x, h-1-y
			case 270:
				dx, dy = y, w-1-x
			}
			o := dy*out.Stride + dx*4
			copy(out.Pix[o:o+4], src[x*4:x*4+4])
		}
	}
	return out
}

// Brightness scales colour channels to percent (1..100) in place.
func Brightness(img *image.RGBA, percent int) {
	if percent >= 100 {
		return
	}
	darken(img, 1-float64(max(percent, 0))/100)
}

// EncodeJPEG encodes at quality, stepping down until it fits maxBytes.
func EncodeJPEG(img image.Image, quality, maxBytes int) ([]byte, error) {
	var buf bytes.Buffer
	return EncodeJPEGInto(&buf, img, quality, maxBytes)
}

// EncodeJPEGInto is EncodeJPEG writing into a reusable buffer. The result
// aliases buf and is valid until buf is next used.
func EncodeJPEGInto(buf *bytes.Buffer, img image.Image, quality, maxBytes int) ([]byte, error) {
	for _, q := range []int{quality, 80, 70, 55, 40, 25} {
		if q > quality {
			continue
		}
		buf.Reset()
		if err := jpeg.Encode(buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		if maxBytes <= 0 || buf.Len() <= maxBytes {
			break
		}
	}
	return buf.Bytes(), nil
}

// EncodeRGB565 packs pixels as 16-bit RGB565.
func EncodeRGB565(img *image.RGBA, bigEndian bool) []byte {
	return EncodeRGB565Into(nil, img, bigEndian)
}

// EncodeRGB565Into appends to dst[:0], reusing its capacity.
func EncodeRGB565Into(dst []byte, img *image.RGBA, bigEndian bool) []byte {
	b := img.Bounds()
	out := dst[:0]
	if cap(out) < b.Dx()*b.Dy()*2 {
		out = make([]byte, 0, b.Dx()*b.Dy()*2)
	}
	for y := 0; y < b.Dy(); y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < b.Dx(); x++ {
			r, g, bl := row[x*4], row[x*4+1], row[x*4+2]
			v := uint16(r>>3)<<11 | uint16(g>>2)<<5 | uint16(bl>>3)
			if bigEndian {
				out = append(out, byte(v>>8), byte(v))
			} else {
				out = append(out, byte(v), byte(v>>8))
			}
		}
	}
	return out
}

// EncodeRGBX packs pixels as R,G,B,0 (NZXT Kraken image buckets).
func EncodeRGBX(img *image.RGBA) []byte { return EncodeRGBXInto(nil, img) }

// EncodeRGBXInto reuses dst's capacity.
func EncodeRGBXInto(dst []byte, img *image.RGBA) []byte {
	b := img.Bounds()
	n := b.Dx() * b.Dy() * 4
	out := dst[:0]
	if cap(out) < n {
		out = make([]byte, n)
	}
	out = out[:n]
	i := 0
	for y := 0; y < b.Dy(); y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < b.Dx(); x++ {
			out[i], out[i+1], out[i+2] = row[x*4], row[x*4+1], row[x*4+2]
			i += 4
		}
	}
	return out
}

// Q565 is a QOI-style compressed RGB565 format used by NZXT Kraken Elite
// screens. Spec: github.com/seritools/q565 (MIT/Apache-2.0). This encoder
// uses the index, diff, luma, run and raw ops (diff-indexed is optional).
const (
	q565Index  = 0x00
	q565Diff   = 0x40
	q565Luma   = 0x80
	q565Run    = 0xC0
	q565RGB565 = 0xFE
	q565End    = 0xFF
)

func q565Hash(p uint16) int { return int(byte(p)+byte(p>>8)) & 63 }

func q565Delta(a, b uint8, bits uint) int {
	d := int8(a-b) << (8 - bits) >> (8 - bits)
	return int(d)
}

// EncodeQ565 compresses an image to Q565.
func EncodeQ565(img *image.RGBA) []byte { return EncodeQ565Into(nil, img) }

// EncodeQ565Into appends to dst[:0], reusing its capacity.
func EncodeQ565Into(dst []byte, img *image.RGBA) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := dst[:0]
	if cap(out) < 8+w*h {
		out = make([]byte, 0, 8+w*h)
	}
	out = append(out, 'q', '5', '6', '5', byte(w), byte(w>>8), byte(h), byte(h>>8))
	var arr [64]uint16
	var prev uint16
	var pr, pg, pb uint8
	run := 0
	flush := func() {
		for run > 0 {
			n := min(run, 62)
			out = append(out, q565Run|byte(n-1))
			run -= n
		}
	}
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			r8, g8, b8 := uint32(row[x*4]), uint32(row[x*4+1]), uint32(row[x*4+2])
			r := uint8((r8*249 + 1014) >> 11)
			g := uint8((g8*253 + 505) >> 10)
			bl := uint8((b8*249 + 1014) >> 11)
			px := uint16(r)<<11 | uint16(g)<<5 | uint16(bl)
			if px == prev {
				run++
				continue
			}
			flush()
			prev = px
			dr, dg, db := q565Delta(r, pr, 5), q565Delta(g, pg, 6), q565Delta(bl, pb, 5)
			pr, pg, pb = r, g, bl
			hsh := q565Hash(px)
			if arr[hsh] == px {
				out = append(out, q565Index|byte(hsh))
				continue
			}
			if dr >= -2 && dr <= 1 && dg >= -2 && dg <= 1 && db >= -2 && db <= 1 {
				out = append(out, q565Diff|byte(dr+2)<<4|byte(dg+2)<<2|byte(db+2))
				continue // diff pixels are not added to the colour array
			}
			rg, bg := dr-dg, db-dg
			if rg >= -8 && rg <= 7 && bg >= -8 && bg <= 7 && dg >= -16 && dg <= 15 {
				out = append(out, q565Luma|byte(dg+16), byte(rg+8)<<4|byte(bg+8))
			} else {
				out = append(out, q565RGB565, byte(px), byte(px>>8))
			}
			arr[hsh] = px
		}
	}
	flush()
	return append(out, q565End)
}
