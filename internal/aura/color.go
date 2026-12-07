package aura

import (
	"image"
	"math"
)

// Dominant returns the colour that characterises a frame, for lights that
// should match the screen: the hue that carries the most colour, at full
// brightness, dimmed when the frame itself is dark. Greys don't vote (a
// white clock on a neon theme shouldn't wash the room white); a frame with
// no colour at all gives its grey.
func Dominant(img *image.RGBA) RGB {
	if img == nil || img.Rect.Empty() {
		return RGB{}
	}
	const bins = 24
	var w [bins]float64
	var sr, sg, sb [bins]float64
	var lum, n float64
	b := img.Rect
	step := max(1, min(b.Dx(), b.Dy())/48)
	for y := b.Min.Y; y < b.Max.Y; y += step {
		row := img.Pix[img.PixOffset(b.Min.X, y):]
		for x := 0; x < b.Dx(); x += step {
			r, g, bl := float64(row[4*x]), float64(row[4*x+1]), float64(row[4*x+2])
			mx, mn := math.Max(r, math.Max(g, bl)), math.Min(r, math.Min(g, bl))
			lum += mx
			n++
			c := mx - mn // chroma: how much colour, and how bright
			if c < 24 {
				continue
			}
			var h float64
			switch mx {
			case r:
				h = math.Mod((g-bl)/c+6, 6)
			case g:
				h = (bl-r)/c + 2
			default:
				h = (r-g)/c + 4
			}
			i := int(h/6*bins) % bins
			w[i] += c
			sr[i] += r * c
			sg[i] += g * c
			sb[i] += bl * c
		}
	}
	if n == 0 {
		return RGB{}
	}
	best := 0
	for i := range w {
		if w[i] > w[best] {
			best = i
		}
	}
	// How bright the lights should be: a frame that is mostly black with a
	// few neon lines still wants them clearly on, a black frame wants them off.
	level := math.Min(1, lum/n/255*3+w[best]/n/255*6)
	if w[best] == 0 {
		g := uint8(lum / n * level)
		return RGB{g, g, g}
	}
	r, g, bl := sr[best]/w[best], sg[best]/w[best], sb[best]/w[best]
	// Saturate: LEDs show a pastel as nearly white.
	mn := math.Min(r, math.Min(g, bl)) * 0.85
	r, g, bl = r-mn, g-mn, bl-mn
	k := 255 / math.Max(r, math.Max(g, bl)) * level
	return RGB{uint8(r * k), uint8(g * k), uint8(bl * k)}
}

// Blend moves from a towards b by t (0..1), for lights that glide instead
// of jumping.
func Blend(a, b RGB, t float64) RGB {
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return RGB{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B)}
}
