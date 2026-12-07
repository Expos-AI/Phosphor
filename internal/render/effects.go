package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
)

// GradientPresets are offered by the editor and used by the built-in themes.
var GradientPresets = map[string][]string{
	"Spectrum":  {"#ff0040", "#ff8a00", "#ffe600", "#00ff88", "#00d0ff", "#4d5bff", "#c400ff", "#ff0040"},
	"Cyber Red": {"#ff003c", "#ff3d3d", "#ff7a00", "#ff003c"},
	"Vaporwave": {"#ff71ce", "#b967ff", "#01cdfe", "#05ffa1", "#ff71ce"},
	"Synthwave": {"#f9c80e", "#f86624", "#ea3546", "#b31e6f", "#662e9b"},
	"Ice":       {"#00f0ff", "#7a5cff", "#00f0ff"},
	"Toxic":     {"#39ff14", "#00ffd5", "#39ff14"},
}

func parseStops(ss []string) []color.NRGBA {
	if len(ss) == 1 {
		if p, ok := GradientPresets[ss[0]]; ok {
			ss = p
		}
	}
	var out []color.NRGBA
	for _, s := range ss {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, ParseColor(s, color.NRGBA{255, 255, 255, 255}))
	}
	return out
}

// gradAt samples stops at t in [0,1].
func gradAt(stops []color.NRGBA, t float64) color.NRGBA {
	if len(stops) == 0 {
		return color.NRGBA{255, 255, 255, 255}
	}
	if len(stops) == 1 {
		return stops[0]
	}
	t = math.Max(0, math.Min(1, t))
	f := t * float64(len(stops)-1)
	i := int(f)
	if i >= len(stops)-1 {
		return stops[len(stops)-1]
	}
	a, b := stops[i], stops[i+1]
	k := f - float64(i)
	return color.NRGBA{lerp8(a.R, b.R, k), lerp8(a.G, b.G, k), lerp8(a.B, b.B, k), lerp8(a.A, b.A, k)}
}

// phase is the animation offset in [0,1) for a speed in cycles per second.
func phase(now time.Time, speed float64) float64 {
	if speed == 0 {
		return 0
	}
	sec := float64(now.UnixMilli()%3_600_000) / 1000
	v := math.Mod(sec*speed, 1)
	if v < 0 {
		v++
	}
	return v
}

// cyc wraps t into [0,1) when the gradient is animated, so it flows.
func cyc(t, shift float64, animated bool) float64 {
	if !animated {
		return t
	}
	v := math.Mod(t+shift, 1)
	if v < 0 {
		v++
	}
	return v
}

// lut samples a gradient into 256 entries (the last wraps to the first when
// animated, so flowing gradients loop seamlessly).
func lut(stops []color.NRGBA) *[256]color.NRGBA {
	var l [256]color.NRGBA
	for i := range l {
		c := gradAt(stops, float64(i)/255)
		// stored premultiplied, ready to be written into an *image.RGBA
		a := uint32(c.A)
		l[i] = color.NRGBA{uint8(uint32(c.R) * a / 255), uint8(uint32(c.G) * a / 255), uint8(uint32(c.B) * a / 255), c.A}
	}
	return &l
}

func lutAt(l *[256]color.NRGBA, t, shift float64, animated bool) color.NRGBA {
	t = cyc(t, shift, animated)
	i := int(t*255 + 0.5)
	if i < 0 {
		i = 0
	} else if i > 255 {
		i = 255
	}
	return l[i]
}

// linearGrad builds an image covering rect with a gradient along angle
// (degrees, 0 = left→right, 90 = top→bottom, 270 = bottom→top).
func linearGrad(ar *arena, rect image.Rectangle, stops []color.NRGBA, angle, shift float64, animated bool) *image.RGBA {
	img := ar.rgba(rect)
	w, h := rect.Dx(), rect.Dy()
	if w == 0 || h == 0 {
		return img
	}
	l := lut(stops)
	a := angle * math.Pi / 180
	dx, dy := math.Cos(a), math.Sin(a)
	if math.Abs(dx) < 1e-9 {
		dx = 0
	}
	if math.Abs(dy) < 1e-9 {
		dy = 0
	}
	span := math.Abs(float64(w)*dx) + math.Abs(float64(h)*dy)
	if span == 0 {
		span = 1
	}
	put := func(o int, c color.NRGBA) {
		img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = c.R, c.G, c.B, c.A
	}
	switch {
	case dy == 0: // horizontal: one row, copied down
		for x := 0; x < w; x++ {
			put(x*4, lutAt(l, (float64(x)-float64(w)/2)*dx/span+0.5, shift, animated))
		}
		for y := 1; y < h; y++ {
			copy(img.Pix[y*img.Stride:y*img.Stride+w*4], img.Pix[:w*4])
		}
	case dx == 0: // vertical: one colour per row
		for y := 0; y < h; y++ {
			c := lutAt(l, (float64(y)-float64(h)/2)*dy/span+0.5, shift, animated)
			for x := 0; x < w; x++ {
				put(y*img.Stride+x*4, c)
			}
		}
	default:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				put(y*img.Stride+x*4, lutAt(l, ((float64(x)-float64(w)/2)*dx+(float64(y)-float64(h)/2)*dy)/span+0.5, shift, animated))
			}
		}
	}
	return img
}

// conic angle tables are cached per geometry (rectangle and centre): atan2
// per pixel is the expensive part. The start angle is applied per frame with
// plain arithmetic, so a rotating ring (or the boot animation) reuses one
// table instead of building, and caching, a new one every frame.
type conicKey struct {
	r      image.Rectangle
	cx, cy float64
}

var conicCache = struct {
	sync.Mutex
	m map[conicKey][]float32
	n int // floats held
}{m: map[conicKey][]float32{}}

// The cache is shared by every screen and the thumbnails. A theme has a
// handful of rings; the float budget (64 MB) is what bounds it when the
// tables are full-screen ones.
const (
	conicMaxEntries = 64
	conicMaxFloats  = 16 << 20
)

// conicGrad builds an angular gradient around (cx,cy): t runs 0→1 from
// start over sweep degrees (clockwise, 0 = 12 o'clock).
func conicGrad(ar *arena, rect image.Rectangle, cx, cy, start, sweep float64, stops []color.NRGBA, shift float64, animated bool) *image.RGBA {
	img := ar.rgba(rect)
	if sweep == 0 {
		sweep = 360
	}
	key := conicKey{rect, cx, cy}
	conicCache.Lock()
	angs, ok := conicCache.m[key]
	conicCache.Unlock()
	if !ok {
		// Built without the lock, so one screen's new ring doesn't stall the
		// others; two building the same table is harmless.
		angs = make([]float32, rect.Dx()*rect.Dy())
		i := 0
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				ang := math.Atan2(float64(x)+0.5-cx, -(float64(y)+0.5-cy)) * 180 / math.Pi
				if ang < 0 {
					ang += 360
				}
				angs[i] = float32(ang)
				i++
			}
		}
		conicCache.Lock()
		for k, v := range conicCache.m { // make room, one table at a time
			if len(conicCache.m) < conicMaxEntries && conicCache.n+len(angs) <= conicMaxFloats {
				break
			}
			delete(conicCache.m, k)
			conicCache.n -= len(v)
		}
		if old, dup := conicCache.m[key]; dup {
			conicCache.n -= len(old)
		}
		conicCache.m[key] = angs
		conicCache.n += len(angs)
		conicCache.Unlock()
	}
	st := float32(math.Mod(math.Mod(start, 360)+360, 360))
	sw := float32(sweep)
	ts := ar.floats(len(angs))
	for i, a := range angs {
		d := a - st
		if d < 0 {
			d += 360
		}
		t := d / sw
		if !animated && t > 1 {
			if d-sw < 360-d {
				t = 1
			} else {
				t = 0
			}
		}
		ts[i] = t
	}
	l := lut(stops)
	i := 0
	for y := 0; y < rect.Dy(); y++ {
		o := y * img.Stride
		for x := 0; x < rect.Dx(); x++ {
			c := lutAt(l, float64(ts[i]), shift, animated)
			img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = c.R, c.G, c.B, c.A
			o += 4
			i++
		}
	}
	return img
}

// boxBlur blurs img in place (three box passes ≈ gaussian).
func boxBlur(ar *arena, img *image.RGBA, radius int) {
	if radius < 1 {
		return
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w == 0 || h == 0 {
		return
	}
	tmp := ar.bytes(len(img.Pix))
	for pass := 0; pass < 3; pass++ {
		blurDir(img.Pix, tmp, w, h, img.Stride, radius, true)
		blurDir(tmp, img.Pix, w, h, img.Stride, radius, false)
	}
}

func blurDir(src, dst []uint8, w, h, stride, r int, horiz bool) {
	n, m := w, h
	step, lineStep := 4, stride
	if !horiz {
		n, m = h, w
		step, lineStep = stride, 4
	}
	div := uint32(2*r + 1)
	for j := 0; j < m; j++ {
		base := j * lineStep
		first, last := base, base+(n-1)*step
		var s0, s1, s2, s3 uint32
		for i := -r; i <= r; i++ {
			o := base + min(max(i, 0), n-1)*step
			s0 += uint32(src[o])
			s1 += uint32(src[o+1])
			s2 += uint32(src[o+2])
			s3 += uint32(src[o+3])
		}
		o := base
		for i := 0; i < n; i++ {
			dst[o], dst[o+1], dst[o+2], dst[o+3] = uint8(s0/div), uint8(s1/div), uint8(s2/div), uint8(s3/div)
			out := base + (i-r)*step
			if out < first {
				out = first
			}
			in := base + (i+r+1)*step
			if in > last {
				in = last
			}
			s0 += uint32(src[in]) - uint32(src[out])
			s1 += uint32(src[in+1]) - uint32(src[out+1])
			s2 += uint32(src[in+2]) - uint32(src[out+2])
			s3 += uint32(src[in+3]) - uint32(src[out+3])
			o += step
		}
	}
}

// maxGlowRadius is in screen pixels: the blur's cost grows with it, and a
// bloom wider than this is a flat haze anyway.
const maxGlowRadius = 1024

// withGlow draws via fn into a transparent layer covering box, then lays a
// blurred, brightened copy (the neon bloom) and the sharp layer onto dst.
func withGlow(ar *arena, dst *image.RGBA, box image.Rectangle, radius float64, fn func(layer *image.RGBA)) {
	rad := int(clampTo(radius, 1, maxGlowRadius))
	box = box.Inset(-3 * rad).Intersect(dst.Bounds())
	if box.Empty() {
		return
	}
	layer := ar.rgba(box)
	fn(layer)
	var glow *image.RGBA
	if rad >= 3 {
		// blur at reduced resolution: much cheaper and indistinguishable for a glow
		k := 2
		if rad >= 6 {
			k = 4
		}
		small := ar.rgba(image.Rect(0, 0, (box.Dx()+k-1)/k, (box.Dy()+k-1)/k))
		xdraw.ApproxBiLinear.Scale(small, small.Bounds(), layer, box, xdraw.Src, nil)
		boxBlur(ar, small, max(1, (rad+k-1)/k))
		glow = ar.rgba(box)
		xdraw.ApproxBiLinear.Scale(glow, box, small, small.Bounds(), xdraw.Src, nil)
	} else {
		glow = ar.rgba(box)
		copy(glow.Pix, layer.Pix)
		boxBlur(ar, glow, rad)
	}
	for i := range glow.Pix { // brighten the bloom (premultiplied, so scale all channels)
		v := uint32(glow.Pix[i]) * 3 / 2
		if v > 255 {
			v = 255
		}
		glow.Pix[i] = uint8(v)
	}
	draw.Draw(dst, box, glow, box.Min, draw.Over)
	draw.Draw(dst, box, layer, box.Min, draw.Over)
}

// sunLayer draws a synthwave sun: a vertically graded disc with horizontal
// bands cut out of its lower half.
func sunLayer(ar *arena, dst *image.RGBA, cx, cy, d float64, stops []color.NRGBA, bands int, shift float64) {
	r := d / 2
	box := image.Rect(int(cx-r-1), int(cy-r-1), int(cx+r+2), int(cy+r+2)).Intersect(dst.Bounds())
	if box.Empty() {
		return
	}
	layer := ar.rgba(box)
	p := newPainter(ar, layer)
	p.begin()
	p.circle(cx, cy, r)
	p.fillSrc(linearGrad(ar, box, stops, 90, 0, false))
	if bands = min(bands, maxCount); bands > 0 {
		top := cy + r*0.05
		span := cy + r - top
		for i := 0; i < bands; i++ {
			// bands get thicker and closer toward the bottom, drifting downward
			t := (float64(i) + shift) / float64(bands)
			y := top + span*t
			th := 1 + (r/9)*t
			for yy := int(y); yy < int(y+th) && yy < box.Max.Y; yy++ {
				if yy < box.Min.Y {
					continue
				}
				row := layer.Pix[layer.PixOffset(box.Min.X, yy) : layer.PixOffset(box.Max.X-1, yy)+4]
				for k := 0; k < len(row); k++ {
					row[k] = 0
				}
			}
		}
	}
	draw.Draw(dst, box, layer, box.Min, draw.Over)
}

// gridLayer draws a scrolling perspective floor inside rect.
func gridLayer(ar *arena, dst *image.RGBA, rect image.Rectangle, col color.NRGBA, lines int, thick float64, shift float64) {
	rect = rect.Intersect(dst.Bounds())
	if rect.Empty() {
		return
	}
	if lines < 2 {
		lines = 10
	}
	lines = min(lines, maxGridLines)
	layer := ar.rgba(rect)
	p := newPainter(ar, layer)
	x0, y0 := float64(rect.Min.X), float64(rect.Min.Y)
	w, h := float64(rect.Dx()), float64(rect.Dy())
	cx := x0 + w/2
	// horizontal lines, denser near the horizon, scrolling toward the viewer
	for i := 0; i < lines; i++ {
		t := (float64(i) + shift) / float64(lines)
		y := y0 + h*math.Pow(t, 2.2)
		c := col
		c.A = uint8(float64(col.A) * math.Min(1, 0.15+t*1.2))
		p.begin()
		p.line(x0, y, x0+w, y, math.Max(1, thick*(0.4+t)))
		p.fill(c)
	}
	// verticals converging on the vanishing point
	n := lines + 2
	for i := -n; i <= n; i++ {
		xb := cx + float64(i)*(w/float64(n))*1.6
		p.begin()
		p.line(cx+float64(i)*w*0.02, y0, xb, y0+h, math.Max(1, thick*0.8))
		p.fill(withOpacity(col, 0.85))
	}
	draw.Draw(dst, rect, layer, rect.Min, draw.Over)
}

// scanlines darkens/tints every n-th row inside rect.
func scanlines(dst *image.RGBA, rect image.Rectangle, col color.NRGBA, every int) {
	rect = rect.Intersect(dst.Bounds())
	if every < 2 {
		every = 3
	}
	a := uint32(col.A)
	for y := rect.Min.Y; y < rect.Max.Y; y += every {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			i := dst.PixOffset(x, y)
			dst.Pix[i] = uint8((uint32(dst.Pix[i])*(255-a) + uint32(col.R)*a) / 255)
			dst.Pix[i+1] = uint8((uint32(dst.Pix[i+1])*(255-a) + uint32(col.G)*a) / 255)
			dst.Pix[i+2] = uint8((uint32(dst.Pix[i+2])*(255-a) + uint32(col.B)*a) / 255)
		}
	}
}
