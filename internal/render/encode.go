package render

import (
	"bytes"
	"image"
	"image/jpeg"
)

// Rotate turns img clockwise by 0/90/180/270 degrees (exact, no resampling).
func Rotate(img *image.RGBA, deg int) *image.RGBA {
	deg = ((deg % 360) + 360) % 360
	if deg == 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var out *image.RGBA
	if deg == 180 {
		out = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		out = image.NewRGBA(image.Rect(0, 0, h, w))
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
	for _, q := range []int{quality, 80, 70, 55, 40, 25} {
		if q > quality {
			continue
		}
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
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
	b := img.Bounds()
	out := make([]byte, 0, b.Dx()*b.Dy()*2)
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
